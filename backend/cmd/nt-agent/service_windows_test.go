//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/agentupdate"
	"puppeteer/backend/internal/platform/winprivate"
)

type serviceExit struct {
	specific bool
	code     uint32
}
type serviceHarness struct {
	controls chan svc.ChangeRequest
	statuses chan svc.Status
	done     chan serviceExit
}

func startService(t *testing.T, h *windowsService) *serviceHarness {
	t.Helper()
	x := &serviceHarness{make(chan svc.ChangeRequest, 16), make(chan svc.Status, 64), make(chan serviceExit, 1)}
	go func() {
		specific, code := h.Execute(nil, x.controls, x.statuses)
		x.done <- serviceExit{specific, code}
	}()
	return x
}
func (x *serviceHarness) status(t *testing.T, want svc.State) svc.Status {
	t.Helper()
	select {
	case s := <-x.statuses:
		if s.State != want {
			t.Fatalf("state %v, want %v", s.State, want)
		}
		if want == svc.Running {
			if s.Accepts != svc.AcceptStop|svc.AcceptShutdown || s.CheckPoint != 0 || s.WaitHint != 0 {
				t.Fatal("invalid running status", s)
			}
		} else if s.Accepts != 0 || s.CheckPoint != 1 || s.WaitHint == 0 {
			t.Fatal("invalid pending status", s)
		}
		return s
	case <-time.After(3 * time.Second):
		t.Fatal("status missing")
		return svc.Status{}
	}
}
func (x *serviceHarness) exit(t *testing.T, want uint32) {
	t.Helper()
	select {
	case v := <-x.done:
		if v.code != want || v.specific != (want != 0) {
			t.Fatalf("exit %+v, want %d", v, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not finish")
	}
	select {
	case s := <-x.statuses:
		t.Fatal("unexpected extra status", s)
	default:
	}
}
func waitCanceled(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation missing")
	}
}

func TestWindowsServiceStopLifecycle(t *testing.T) {
	for _, cmd := range []svc.Cmd{svc.Stop, svc.Shutdown} {
		t.Run(map[svc.Cmd]string{svc.Stop: "stop", svc.Shutdown: "shutdown"}[cmd], func(t *testing.T) {
			canceled, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			h := &windowsService{prepare: func(context.Context) (func(context.Context) error, error) {
				return func(ctx context.Context) error { <-ctx.Done(); close(canceled); <-release; return ctx.Err() }, nil
			}}
			x := startService(t, h)
			x.status(t, svc.StartPending)
			running := x.status(t, svc.Running)
			for _, control := range []svc.Cmd{svc.Interrogate, svc.Pause, svc.Continue} {
				x.controls <- svc.ChangeRequest{Cmd: control, CurrentStatus: svc.Status{State: svc.Stopped}}
				if got := x.status(t, svc.Running); got != running {
					t.Fatal("caller forged status")
				}
			}
			x.controls <- svc.ChangeRequest{Cmd: cmd}
			pending := x.status(t, svc.StopPending)
			waitCanceled(t, canceled)
			x.controls <- svc.ChangeRequest{Cmd: svc.Stop}
			if x.status(t, svc.StopPending) != pending {
				t.Fatal("duplicate stop reset state")
			}
			select {
			case <-x.done:
				t.Fatal("reported termination before cleanup")
			default:
			}
			release <- struct{}{}
			x.exit(t, 0)
		})
	}
}

func TestWindowsServiceFailures(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(context.Context) (func(context.Context) error, error)
		code    uint32
		running bool
	}{
		{"initialization", func(context.Context) (func(context.Context) error, error) {
			return nil, errors.New("secret must not become status")
		}, serviceInitFailed, false},
		{"nil-worker", func(context.Context) (func(context.Context) error, error) { return nil, nil }, serviceInitFailed, false},
		{"worker-error", func(context.Context) (func(context.Context) error, error) {
			return func(context.Context) error { return errors.New("private error") }, nil
		}, serviceWorkerFailed, true},
		{"worker-unexpected-exit", func(context.Context) (func(context.Context) error, error) {
			return func(context.Context) error { return nil }, nil
		}, serviceWorkerFailed, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			x := startService(t, &windowsService{prepare: tt.prepare})
			x.status(t, svc.StartPending)
			if tt.running {
				x.status(t, svc.Running)
			}
			x.exit(t, tt.code)
		})
	}
	x := startService(t, &windowsService{})
	x.exit(t, serviceInvalid)
}

func TestWindowsServiceStartTimeoutAndEarlyStop(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		name := "early-stop"
		if timeout {
			name = "start-timeout"
		}
		t.Run(name, func(t *testing.T) {
			canceled, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			h := &windowsService{startWait: 30 * time.Millisecond, prepare: func(ctx context.Context) (func(context.Context) error, error) {
				<-ctx.Done()
				close(canceled)
				<-release
				return nil, ctx.Err()
			}}
			if !timeout {
				h.startWait = time.Minute
			}
			x := startService(t, h)
			x.status(t, svc.StartPending)
			if !timeout {
				x.controls <- svc.ChangeRequest{Cmd: svc.Stop}
			}
			x.status(t, svc.StopPending)
			waitCanceled(t, canceled)
			select {
			case <-x.done:
				t.Fatal("returned while initialization still running")
			default:
			}
			release <- struct{}{}
			code := uint32(0)
			if timeout {
				code = serviceStartTimeout
			}
			x.exit(t, code)
		})
	}
}

func TestWindowsServiceStopTimeoutAndLostControls(t *testing.T) {
	for _, lost := range []bool{false, true} {
		name := "stop-timeout"
		if lost {
			name = "controls-closed"
		}
		t.Run(name, func(t *testing.T) {
			canceled, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			h := &windowsService{stopWait: 30 * time.Millisecond, prepare: func(context.Context) (func(context.Context) error, error) {
				return func(ctx context.Context) error { <-ctx.Done(); close(canceled); <-release; return nil }, nil
			}}
			x := startService(t, h)
			x.status(t, svc.StartPending)
			x.status(t, svc.Running)
			if lost {
				close(x.controls)
			} else {
				x.controls <- svc.ChangeRequest{Cmd: svc.Stop}
			}
			pending := x.status(t, svc.StopPending)
			waitCanceled(t, canceled)
			time.Sleep(60 * time.Millisecond)
			select {
			case <-x.done:
				t.Fatal("timeout falsely reported stopped")
			default:
			}
			if !lost {
				x.controls <- svc.ChangeRequest{Cmd: svc.Interrogate}
				if x.status(t, svc.StopPending) != pending {
					t.Fatal("timeout invented cleanup progress")
				}
			}
			release <- struct{}{}
			code := uint32(serviceStopTimeout)
			if lost {
				code = serviceControlLost
			}
			x.exit(t, code)
		})
	}
}

func serviceConfigPath(t *testing.T, c agent.Config) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := winprivate.CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agent.json")
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err = winprivate.Create(path, raw); err != nil {
		t.Fatal(err)
	}
	return path
}
func serviceFixture() agent.Config {
	return agent.Config{Endpoint: "https://127.0.0.1:1", AgentID: "f4316150-6b93-407e-91d8-982eeb9d35b8", DeviceKey: strings.Repeat("a", 64)}
}

func TestWindowsServiceConfiguration(t *testing.T) {
	c := serviceFixture()
	path := serviceConfigPath(t, c)
	h := serviceParsingFixture(t, path)
	run, err := h.prepare(context.Background())
	if err != nil || run == nil {
		t.Fatal("valid config", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = h.prepare(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
	cases := map[string]func(*agent.Config){
		"invalid-windows-unit": func(c *agent.Config) { c.WindowsServiceUnits = []agent.WindowsServiceUnit{{}} },
		"linux-file-unit":      func(c *agent.Config) { c.FileUnits = []agent.FileUnit{{}} },
		"linux-service-unit":   func(c *agent.Config) { c.ServiceUnits = []agent.ServiceUnit{{}} },
		"probe-id":             func(c *agent.Config) { c.ProbeAssetID = "invalid" },
		"device-id":            func(c *agent.Config) { c.AgentID = "bad" }, "device-key": func(c *agent.Config) { c.DeviceKey = strings.Repeat("z", 64) },
		"pending-key": func(c *agent.Config) { c.PendingKey = "bad" }, "http": func(c *agent.Config) { c.Endpoint = "http://localhost" },
		"insecure": func(c *agent.Config) { c.AllowInsecureDevelopment = true }, "updates": func(c *agent.Config) { c.Updates = &agentupdate.Config{} },
		"disk-paths": func(c *agent.Config) { c.DiskPaths = []string{`C:\`} }, "ca-file": func(c *agent.Config) { c.CAFile = "ca.pem" },
		"client-key": func(c *agent.Config) { c.KeyFile = "key.pem" }, "reserved-header": func(c *agent.Config) { c.Headers = map[string]string{"Authorization": "secret"} },
	}
	cases["noncanonical-id"] = func(c *agent.Config) { c.AgentID = strings.ToUpper(c.AgentID) }
	cases["noncanonical-probe"] = func(c *agent.Config) { c.ProbeAssetID = strings.ToUpper(c.AgentID) }
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := serviceFixture()
			edit(&cfg)
			h := serviceParsingFixture(t, serviceConfigPath(t, cfg))
			if _, err := h.prepare(context.Background()); err == nil {
				t.Fatal("unsafe configuration accepted")
			}
		})
	}
	for name, raw := range map[string]string{"unknown-field": `{"unknown":true}`, "trailing": `{} {}`, "broken": `{`} {
		t.Run(name, func(t *testing.T) {
			p := serviceConfigPath(t, c)
			if err := winprivate.Replace(p, []byte(raw)); err != nil {
				t.Fatal(err)
			}
			if _, err := serviceParsingFixture(t, p).prepare(context.Background()); err == nil {
				t.Fatal("malformed config accepted")
			}
		})
	}
	ordinary := filepath.Join(t.TempDir(), "agent.json")
	raw, _ := json.Marshal(c)
	if err := os.WriteFile(ordinary, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := serviceParsingFixture(t, ordinary).prepare(context.Background()); err == nil {
		t.Fatal("unsafe ACL accepted")
	}
}

func TestWindowsServiceStopsRealWorker(t *testing.T) {
	contacted := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case contacted <- struct{}{}:
		default:
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	c := serviceFixture()
	c.Endpoint = srv.URL
	c.AllowInsecureDevelopment = true
	// Isolated development transport is injected only in this test. The service
	// configuration factory rejects it. Running means local readiness, not online.
	h := &windowsService{prepare: func(context.Context) (func(context.Context) error, error) {
		return func(ctx context.Context) error { return runAgent(ctx, c, "", "") }, nil
	}}
	x := startService(t, h)
	x.status(t, svc.StartPending)
	x.status(t, svc.Running)
	waitCanceled(t, contacted)
	x.controls <- svc.ChangeRequest{Cmd: svc.Stop}
	x.status(t, svc.StopPending)
	x.exit(t, 0)
}

func TestWindowsServiceConfiguredWorker(t *testing.T) {
	x := startService(t, serviceParsingFixture(t, serviceConfigPath(t, serviceFixture())))
	x.status(t, svc.StartPending)
	x.status(t, svc.Running)
	x.controls <- svc.ChangeRequest{Cmd: svc.Shutdown}
	x.status(t, svc.StopPending)
	x.exit(t, 0)
}

func TestWindowsServiceCleanupFailure(t *testing.T) {
	h := &windowsService{prepare: func(context.Context) (func(context.Context) error, error) {
		return func(ctx context.Context) error { <-ctx.Done(); return errors.New("cleanup failed") }, nil
	}}
	x := startService(t, h)
	x.status(t, svc.StartPending)
	x.status(t, svc.Running)
	x.controls <- svc.ChangeRequest{Cmd: svc.Stop}
	x.status(t, svc.StopPending)
	x.exit(t, serviceWorkerFailed)
}

// Exercise parsing and the worker with personal test credentials; this helper
// deliberately does not claim to test the production LocalSystem identity path.
func serviceParsingFixture(t *testing.T, path string) *windowsService {
	t.Helper()
	return &windowsService{prepare: func(ctx context.Context) (func(context.Context) error, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := winprivate.Read(path)
		if err != nil {
			return nil, err
		}
		return prepareWindowsConfig(ctx, path, raw)
	}}
}

func TestWindowsServiceIdentityGate(t *testing.T) {
	if winprivate.RequireLocalSystem() == nil {
		t.Skip("non-System rejection requires a non-System process")
	}
	path := filepath.Join(t.TempDir(), "missing.json")
	h := newWindowsService(path)
	if _, err := h.prepare(context.Background()); !errors.Is(err, winprivate.ErrServiceIdentity) {
		t.Fatal("service did not reject process identity before file access", err)
	}
	x := startService(t, h)
	x.status(t, svc.StartPending)
	x.exit(t, serviceInitFailed)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("identity rejection created configuration", err)
	}
}

func TestWindowsServiceLocalSystemFactory(t *testing.T) {
	if winprivate.RequireLocalSystem() != nil {
		t.Skip("requires an actual LocalSystem test process")
	}
	store := winprivate.MachineStore{}
	dir := filepath.Join(t.TempDir(), "machine")
	if err := store.CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agent.json")
	raw, _ := json.Marshal(serviceFixture())
	if err := store.Create(path, raw); err != nil {
		t.Fatal(err)
	}
	x := startService(t, newWindowsService(path))
	x.status(t, svc.StartPending)
	x.status(t, svc.Running)
	x.controls <- svc.ChangeRequest{Cmd: svc.Stop}
	x.status(t, svc.StopPending)
	x.exit(t, 0)
	// Default Agent persistence under SYSTEM must retain the machine profile.
	cfg := serviceFixture()
	cfg.PendingKey = strings.Repeat("b", 64)
	if err := agent.SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Read(path)
	if err != nil {
		t.Fatal("SaveConfig changed machine ACL", err)
	}
	var disk agent.Config
	if json.Unmarshal(saved, &disk) != nil || disk.PendingKey != cfg.PendingKey {
		t.Fatal("machine configuration not persisted")
	}
}
