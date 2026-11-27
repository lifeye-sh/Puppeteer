package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

func windowsPreparationFixture(t *testing.T) (Config, projectwindowsjob.PrepareRequest) {
	t.Helper()
	s := projectwindowsjob.Scope{Owner: projectfilejob.Owner{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), TargetID: uuid.NewString(), RunnerID: uuid.NewString()}, Name: "worker", PublicationRoot: `C:\PDR\public`, WrapperSHA256: strings.Repeat("f", 64), Account: "LocalService"}
	s.Binding = projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: s.Owner.ProjectID, UnitID: s.Owner.UnitID}, ReaderSID: "S-1-5-80-1-2-3-4-5"}
	s.WrapperExecutable = s.PublicationRoot + `\` + s.Binding.Directory() + `\nt-app-runner.exe`
	now := time.Now().UTC().Add(-time.Second)
	hash := sha256.Sum256([]byte("zip"))
	q := projectwindowsjob.PrepareRequest{Files: projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: s.Owner.ProjectID, PlanID: uuid.NewString(), PlanSHA256: strings.Repeat("a", 64), RunID: uuid.NewString(), TargetID: s.Owner.TargetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: s.Owner.RunnerID, LeaseEpoch: 1}, UnitID: s.Owner.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}, ArtifactSHA256: hex.EncodeToString(hash[:]), ArtifactSize: 3, IssuedAt: now, Deadline: now.Add(time.Minute)}, Program: projectwrapper.Program{Executable: "app.exe", WorkingDirectory: ".", Arguments: []string{}, Environment: []string{"SECRET=value"}, MaxProcesses: 2}, Health: projectprocess.Health{Kind: "tcp", Port: 18080, Timeout: time.Second, Interval: time.Millisecond, Attempts: 1}}
	c := Config{AgentID: s.Owner.RunnerID, ProbeAssetID: s.Owner.TargetID, WindowsServiceUnits: []WindowsServiceUnit{{Root: `C:\PDR\private`, Scope: s}}}
	if q.Validate(s) != nil || c.validateWindowsServiceUnitsFor("windows") != nil {
		t.Fatal("invalid fixture")
	}
	return c, q
}
func TestWindowsUnitsRequireExclusiveLocalBindings(t *testing.T) {
	c, _ := windowsPreparationFixture(t)
	if c.validateWindowsServiceUnitsFor("linux") == nil {
		t.Fatal("Linux accepted Windows configuration")
	}
	for _, root := range []string{`C:\`, `C:\PDR\..\private`, `C:\pdr\PUBLIC`, `C:\PDR\public\child`, `C:\PDR`, `\\server\share`, `C:/PDR/private`, `C:\PDR\private:stream`, `c:\PDR\private`} {
		bad := c
		bad.WindowsServiceUnits = append([]WindowsServiceUnit{}, c.WindowsServiceUnits...)
		bad.WindowsServiceUnits[0].Root = root
		if bad.validateWindowsServiceUnitsFor("windows") == nil {
			t.Fatal("unsafe root", root)
		}
	}
	bad := c
	bad.ProbeAssetID = uuid.NewString()
	if bad.validateWindowsServiceUnitsFor("windows") == nil {
		t.Fatal("wrong asset")
	}
	bad = c
	bad.FileUnits = []FileUnit{{}}
	if bad.validateWindowsServiceUnitsFor("windows") == nil {
		t.Fatal("mixed units")
	}
	bad = c
	bad.WindowsServiceUnits = append(append([]WindowsServiceUnit{}, c.WindowsServiceUnits...), c.WindowsServiceUnits[0])
	if bad.validateWindowsServiceUnitsFor("windows") == nil {
		t.Fatal("duplicate unit")
	}
}

func preparationStreams(t *testing.T) (*yamux.Stream, *yamux.Stream) {
	t.Helper()
	a, b := net.Pipe()
	config := yamux.DefaultConfig()
	config.LogOutput = io.Discard
	client, err := yamux.Client(a, config)
	if err != nil {
		t.Fatal(err)
	}
	server, err := yamux.Server(b, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); server.Close() })
	left, err := client.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	right, err := server.AcceptStream()
	if err != nil {
		t.Fatal(err)
	}
	left.SetDeadline(time.Now().Add(3 * time.Second))
	right.SetDeadline(time.Now().Add(3 * time.Second))
	return left, right
}
func TestWindowsPreparationStreamRoundTripAndRejects(t *testing.T) {
	for _, kind := range []string{"ready", "epoch", "scope", "target", "platform", "program", "oversized", "truncated"} {
		t.Run(kind, func(t *testing.T) {
			c, q := windowsPreparationFixture(t)
			s := c.WindowsServiceUnits[0].Scope
			m, program, err := projectwindowsjob.NewPreparationMessage(s, q, 7)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "epoch":
				m.ConnectionEpoch++
			case "scope":
				m.ScopeSHA256 = strings.Repeat("0", 64)
			case "target":
				m.Files.Binding.TargetID = uuid.NewString()
			case "platform":
				m.Files.Platform.Architecture = "arm64"
			case "program":
				program[0] = ' '
			case "oversized":
				m.ProgramSize = projectwindowsjob.MaxProgramBytes + 1
			}
			raw, _ := json.Marshal(m)
			client, server := preparationStreams(t)
			var called atomic.Int32
			fake := func(ctx context.Context, u WindowsServiceUnit, request projectwindowsjob.PrepareRequest, data []byte, authorize func(context.Context) error) (projectwindowsjob.PreparedReceipt, error) {
				called.Add(1)
				if err := authorize(ctx); err != nil {
					return projectwindowsjob.PreparedReceipt{}, err
				}
				if string(data) != "zip" || request.Query() != q.Query() || u.Root != c.WindowsServiceUnits[0].Root {
					return projectwindowsjob.PreparedReceipt{}, projectrunner.ErrDenied
				}
				now := time.Now().UTC()
				scope, _ := s.Digest()
				return projectwindowsjob.PreparedReceipt{Binding: q.Files.Binding, ScopeSHA256: scope, RequestSHA256: q.Query().RequestSHA256, State: "ready", ConfigSHA256: strings.Repeat("a", 64), ManifestSHA256: strings.Repeat("b", 64), StartedAt: now, FinishedAt: now}, nil
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer server.Close()
				serveWindowsPreparationWith(context.Background(), server, 7, c, &probeAttempts{}, raw, q.Files.Platform, fake)
			}()
			if kind == "truncated" {
				client.Write([]byte("zi"))
				client.Close()
			} else {
				client.Write(append([]byte("zip"), program...))
			}
			response, readErr := projectrunner.ReadProbeFrame(client)
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("stream did not terminate")
			}
			if kind == "ready" {
				if readErr != nil || called.Load() != 1 {
					t.Fatal(readErr, called.Load())
				}
				if _, err = projectwindowsjob.DecodePreparedReceipt(response, s, q); err != nil {
					t.Fatal(err)
				}
			} else if readErr == nil || called.Load() != 0 {
				t.Fatal("invalid request reached preparation", readErr, called.Load())
			}
		})
	}
}

func TestWindowsPreparationStreamDisconnectCancelsEffects(t *testing.T) {
	for _, extra := range []bool{false, true} {
		t.Run(map[bool]string{false: "disconnect", true: "trailing-byte"}[extra], func(t *testing.T) {
			c, q := windowsPreparationFixture(t)
			m, program, _ := projectwindowsjob.NewPreparationMessage(c.WindowsServiceUnits[0].Scope, q, 1)
			raw, _ := json.Marshal(m)
			client, server := preparationStreams(t)
			entered := make(chan struct{})
			done := make(chan struct{})
			attempts := &probeAttempts{}
			fake := func(ctx context.Context, _ WindowsServiceUnit, _ projectwindowsjob.PrepareRequest, _ []byte, authorize func(context.Context) error) (projectwindowsjob.PreparedReceipt, error) {
				close(entered)
				<-ctx.Done()
				return projectwindowsjob.PreparedReceipt{}, authorize(ctx)
			}
			go func() {
				defer close(done)
				defer server.Close()
				serveWindowsPreparationWith(context.Background(), server, 1, c, attempts, raw, q.Files.Platform, fake)
			}()
			client.Write(append([]byte("zip"), program...))
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("preparation not entered")
			}
			if extra {
				client.Write([]byte{1})
			} else {
				client.Close()
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("disconnect did not cancel")
			}
			attempts.mu.Lock()
			count := attempts.filesRunning
			attempts.mu.Unlock()
			if count != 0 {
				t.Fatal("slot leaked")
			}
		})
	}
}

func TestWindowsPreparationStreamParentCancellationWhileReading(t *testing.T) {
	c, q := windowsPreparationFixture(t)
	m, _, _ := projectwindowsjob.NewPreparationMessage(c.WindowsServiceUnits[0].Scope, q, 1)
	raw, _ := json.Marshal(m)
	client, server := preparationStreams(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	var called atomic.Int32
	fake := func(context.Context, WindowsServiceUnit, projectwindowsjob.PrepareRequest, []byte, func(context.Context) error) (projectwindowsjob.PreparedReceipt, error) {
		called.Add(1)
		return projectwindowsjob.PreparedReceipt{}, nil
	}
	go func() {
		defer close(done)
		defer server.Close()
		serveWindowsPreparationWith(ctx, server, 1, c, &probeAttempts{}, raw, q.Files.Platform, fake)
	}()
	client.Write([]byte("z"))
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("parent cancellation did not unblock partial payload")
	}
	if called.Load() != 0 {
		t.Fatal("partial artifact reached driver")
	}
}
