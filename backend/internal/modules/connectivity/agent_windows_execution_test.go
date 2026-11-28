package connectivity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/hashicorp/yamux"
	"io"
	"net"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWindowsExecutionCapabilityRequiresMatchingExplicitUnits(t *testing.T) {
	for _, kind := range []string{"valid", "no-opt-in", "no-preparation", "changed", "duplicate", "empty"} {
		t.Run(kind, func(t *testing.T) {
			s := windowsCapabilityFixture()
			ch := &agentChannel{windowsServiceUnits: map[string]projectwindowsjob.Scope{s.Owner.UnitID: s}}
			units := []projectwindowsjob.Scope{s}
			enabled := true
			switch kind {
			case "no-opt-in":
				enabled = false
			case "no-preparation":
				ch.windowsServiceUnits = nil
			case "changed":
				units[0].WrapperSHA256 = strings.Repeat("f", 64)
			case "duplicate":
				units = append(units, s)
			case "empty":
				units = nil
			}
			err := ch.registerWindowsExecutionUnits(enabled, units)
			if kind == "valid" {
				if err != nil || ch.windowsExecutionUnits[s.Owner.UnitID] != s {
					t.Fatal(err)
				}
			} else if err == nil || len(ch.windowsExecutionUnits) > 0 {
				t.Fatal("unapproved execution capability accepted")
			}
		})
	}
}
func TestWindowsExecutionTransferRechecksAuthorityAndReceipt(t *testing.T) {
	for _, kind := range []string{"success", "wrong-binding", "revoked", "deny-result", "parent-cancel"} {
		t.Run(kind, func(t *testing.T) {
			s := windowsCapabilityFixture()
			now := time.Now().UTC().Add(-time.Second)
			scope, _ := s.Digest()
			files := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: s.Owner.ProjectID, PlanID: uuid.NewString(), PlanSHA256: strings.Repeat("a", 64), RunID: uuid.NewString(), TargetID: s.Owner.TargetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: s.Owner.RunnerID, LeaseEpoch: 1}, UnitID: s.Owner.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}, ArtifactSHA256: strings.Repeat("b", 64), ArtifactSize: 3, IssuedAt: now, Deadline: now.Add(time.Minute)}
			q := projectwindowsjob.PreparedExecution{Preparation: projectwindowsjob.PreparationQuery{Files: files, RequestSHA256: strings.Repeat("c", 64)}, ConfigSHA256: strings.Repeat("d", 64), ManifestSHA256: strings.Repeat("e", 64)}
			m := projectwindowsjob.ExecutionMessage{Type: projectwindowsjob.ExecutionStream, ConnectionEpoch: 8, ScopeSHA256: scope, QueryID: uuid.NewString(), Request: q, IssuedAt: files.IssuedAt, Deadline: files.Deadline}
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
			var checks atomic.Int32
			guard := func(ctx context.Context) error {
				checks.Add(1)
				if revoked.Load() {
					return projectrunner.ErrDenied
				}
				return ctx.Err()
			}
			peerDone := make(chan error, 1)
			go func() {
				stream, e := server.AcceptStream()
				if e != nil {
					peerDone <- e
					return
				}
				defer stream.Close()
				stream.SetDeadline(time.Now().Add(3 * time.Second))
				raw, e := projectrunner.ReadProbeFrame(stream)
				if e != nil {
					peerDone <- e
					return
				}
				received, e := projectwindowsjob.DecodeExecutionMessage(raw)
				if e != nil || received != m {
					peerDone <- projectrunner.ErrInvalid
					return
				}
				if kind == "revoked" || kind == "parent-cancel" {
					if kind == "revoked" {
						revoked.Store(true)
					} else {
						cancel()
					}
					var extra [1]byte
					_, e = stream.Read(extra[:])
					peerDone <- e
					return
				}
				body, _ := json.Marshal(q)
				hash := sha256.Sum256(body)
				v := &projectwindowsjob.ExecutionVersion{AttemptID: files.Binding.RequestID, ArtifactSHA256: files.ArtifactSHA256, ConfigSHA256: q.ConfigSHA256, ManifestSHA256: q.ManifestSHA256}
				finished := time.Now().UTC()
				r := projectwindowsjob.ExecutionReceipt{Type: m.Type, QueryID: m.QueryID, ConnectionEpoch: m.ConnectionEpoch, ScopeSHA256: scope, RequestSHA256: hex.EncodeToString(hash[:]), Binding: files.Binding, Revision: 1, State: projectrunner.Succeeded, Reason: "healthy", Steps: []projectwindowsjob.Step{{Name: "install_candidate", State: "succeeded"}, {Name: "verify_identity", State: "succeeded"}, {Name: "start_candidate", State: "succeeded"}, {Name: "health_candidate", State: "succeeded"}}, Installed: v, Current: v, StartedAt: now, FinishedAt: &finished, ObservedAt: finished}
				if kind == "wrong-binding" {
					r.Binding.LeaseEpoch++
				}
				if kind == "deny-result" {
					revoked.Store(true)
				}
				peerDone <- projectrunner.WriteProbeFrame(stream, r)
			}()
			started := time.Now()
			raw, err := transferWindowsExecution(ctx, client, s, m, guard)
			if time.Since(started) > 2*time.Second {
				t.Fatal("revoked stream retained stale lease")
			}
			if kind == "success" {
				if err != nil || !json.Valid(raw) || checks.Load() < 2 {
					t.Fatal(err, checks.Load())
				}
			} else if err == nil || len(raw) > 0 {
				t.Fatal("untrusted execution result accepted")
			}
			select {
			case e := <-peerDone:
				if (kind == "success" || kind == "wrong-binding" || kind == "deny-result") && e != nil {
					t.Fatal(e)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("peer leaked")
			}
		})
	}
}
