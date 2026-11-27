package connectivity

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/hashicorp/yamux"
	"io"
	"net"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"puppeteer/backend/internal/platform/projectwrapper"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func windowsCapabilityFixture() projectwindowsjob.Scope {
	s := projectwindowsjob.Scope{Owner: projectfilejob.Owner{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), TargetID: uuid.NewString(), RunnerID: uuid.NewString()}, Name: "worker", PublicationRoot: `C:\PDR\public`, WrapperSHA256: strings.Repeat("a", 64), Account: "LocalService"}
	s.Binding = projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: s.Owner.ProjectID, UnitID: s.Owner.UnitID}, ReaderSID: "S-1-5-80-1-2-3-4-5"}
	s.WrapperExecutable = s.PublicationRoot + `\` + s.Binding.Directory() + `\nt-app-runner.exe`
	return s
}
func TestWindowsPreparationCapabilityBinding(t *testing.T) {
	s := windowsCapabilityFixture()
	for _, kind := range []string{"valid", "no-probe", "linux", "wrong-agent", "wrong-target", "duplicate", "no-opt-in", "empty", "too-many", "mixed"} {
		t.Run(kind, func(t *testing.T) {
			ch := &agentChannel{probe: true, probeAssetID: s.Owner.TargetID, probePlatform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}}
			units := []projectwindowsjob.Scope{s}
			requested := true
			agentID := s.Owner.RunnerID
			switch kind {
			case "no-probe":
				ch.probe = false
			case "linux":
				ch.probePlatform.OS = "linux"
			case "wrong-agent":
				agentID = uuid.NewString()
			case "wrong-target":
				ch.probeAssetID = uuid.NewString()
			case "duplicate":
				units = append(units, s)
			case "no-opt-in":
				requested = false
			case "empty":
				units = nil
			case "too-many":
				units = make([]projectwindowsjob.Scope, 17)
			case "mixed":
				ch.fileUnits = map[string]projectrunner.FileUnitCapability{"unit": {}}
			}
			err := ch.registerWindowsServiceUnits(agentID, requested, units)
			if kind == "valid" {
				if err != nil || ch.windowsServiceUnits[s.Owner.UnitID] != s {
					t.Fatal(err)
				}
			} else if err == nil || len(ch.windowsServiceUnits) != 0 {
				t.Fatal("bad advertisement accepted", err)
			}
		})
	}
}

func TestWindowsPreparationTransferChecksReceiptAndRevocation(t *testing.T) {
	for _, kind := range []string{"ready", "wrong-request", "revoked", "parent-cancel", "denied-before-send"} {
		t.Run(kind, func(t *testing.T) {
			s := windowsCapabilityFixture()
			now := time.Now().UTC().Add(-time.Second)
			q := projectwindowsjob.PrepareRequest{Files: projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: s.Owner.ProjectID, PlanID: uuid.NewString(), PlanSHA256: strings.Repeat("a", 64), RunID: uuid.NewString(), TargetID: s.Owner.TargetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: s.Owner.RunnerID, LeaseEpoch: 1}, UnitID: s.Owner.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}, ArtifactSHA256: strings.Repeat("b", 64), ArtifactSize: 3, IssuedAt: now, Deadline: now.Add(time.Minute)}, Program: projectwrapper.Program{Executable: "app.exe", WorkingDirectory: ".", Arguments: []string{}, Environment: []string{}, MaxProcesses: 2}, Health: projectprocess.Health{Kind: "tcp", Port: 18080, Timeout: time.Second, Interval: time.Millisecond, Attempts: 1}}
			m, program, err := projectwindowsjob.NewPreparationMessage(s, q, 9)
			if err != nil {
				t.Fatal(err)
			}
			a, b := net.Pipe()
			config := yamux.DefaultConfig()
			config.LogOutput = io.Discard
			client, err := yamux.Client(a, config)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			server, err := yamux.Server(b, config)
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var revoked atomic.Bool
			var guardCalls atomic.Int32
			guard := func(ctx context.Context) error {
				guardCalls.Add(1)
				if kind == "denied-before-send" || revoked.Load() {
					return projectrunner.ErrDenied
				}
				return ctx.Err()
			}
			peerDone := make(chan error, 1)
			go func() {
				stream, err := server.AcceptStream()
				if err != nil {
					peerDone <- err
					return
				}
				defer stream.Close()
				stream.SetDeadline(time.Now().Add(3 * time.Second))
				raw, err := projectrunner.ReadProbeFrame(stream)
				if err != nil {
					peerDone <- err
					return
				}
				message, err := projectwindowsjob.DecodePreparationMessage(raw)
				if err != nil {
					peerDone <- err
					return
				}
				body := make([]byte, message.Files.ArtifactSize+message.ProgramSize)
				_, err = io.ReadFull(stream, body)
				if err != nil {
					peerDone <- err
					return
				}
				request, err := message.Request(s, body[3:])
				if err != nil || string(body[:3]) != "zip" || request.Query() != q.Query() {
					peerDone <- projectrunner.ErrInvalid
					return
				}
				if kind == "revoked" || kind == "parent-cancel" {
					if kind == "revoked" {
						revoked.Store(true)
					} else {
						cancel()
					}
					// Keep the peer open while the caller revokes its own read. This
					// detects FIN-only cancellation that would wait for the old lease.
					var extra [1]byte
					_, err = stream.Read(extra[:])
					peerDone <- err
					return
				}
				scope, _ := s.Digest()
				at := time.Now().UTC()
				r := projectwindowsjob.PreparedReceipt{Binding: q.Files.Binding, ScopeSHA256: scope, RequestSHA256: q.Query().RequestSHA256, State: "ready", ConfigSHA256: strings.Repeat("c", 64), ManifestSHA256: strings.Repeat("d", 64), StartedAt: at, FinishedAt: at}
				if kind == "wrong-request" {
					r.Binding.RequestID = uuid.NewString()
				}
				peerDone <- projectrunner.WriteProbeFrame(stream, r)
			}()
			started := time.Now()
			raw, err := transferWindowsPreparation(ctx, client, s, q, m, []byte("zip"), program, guard)
			if time.Since(started) > 2*time.Second {
				t.Fatal("cancellation waited for stale lease")
			}
			if kind == "ready" {
				if err != nil || !json.Valid(raw) {
					t.Fatal(err)
				}
				if guardCalls.Load() < 2 {
					t.Fatal("missing final authorization")
				}
			} else if err == nil || len(raw) != 0 {
				t.Fatal("invalid result accepted")
			}
			select {
			case peerErr := <-peerDone:
				if (kind == "ready" || kind == "wrong-request") && peerErr != nil {
					t.Fatal(peerErr)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("peer did not terminate")
			}
		})
	}
}
