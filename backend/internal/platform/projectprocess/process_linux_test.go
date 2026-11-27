//go:build linux

package projectprocess

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectfiles"
)

func privatePayload(t *testing.T) *os.Root {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}
func nonRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("foreground application tests require a non-root container")
	}
}
func helperSpec(t *testing.T, port int) Spec {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Spec{Executable: binary, Arguments: []string{"-test.run=^TestProcessHelper$"}, Environment: []string{"NT_PDR_PROCESS_HELPER=1", "PORT=" + strconv.Itoa(port)}, StartTimeout: 3 * time.Second, StopTimeout: 100 * time.Millisecond, Health: healthFor(port, "v1")}
}
func assertClosed(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 50*time.Millisecond)
		if err != nil {
			return
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatal("owned process still accepts connections", port)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProcessHelper(t *testing.T) {
	if os.Getenv("NT_PDR_PROCESS_HELPER") != "1" {
		t.Skip("child helper")
	}
	if os.Getenv("PDR_SHOULD_NOT_INHERIT") != "" {
		os.Exit(21)
	}
	if os.Getenv("MODE") == "supervisor" {
		root, err := os.OpenRoot(".")
		if err != nil {
			os.Exit(27)
		}
		defer root.Close()
		port, err := strconv.Atoi(os.Getenv("PORT"))
		if err != nil {
			os.Exit(28)
		}
		process, err := Start(context.Background(), root, helperSpec(t, port))
		if err != nil {
			os.Exit(29)
		}
		if err = root.WriteFile("supervisor-ready", []byte("ready"), 0600); err != nil {
			process.Stop()
			os.Exit(30)
		}
		process.Wait()
		os.Exit(31)
	}
	if os.Getenv("MODE") == "exit" {
		os.Exit(17)
	}
	if os.Getenv("MODE") == "ignore" || os.Getenv("MODE") == "descendant" {
		signal.Ignore(syscall.SIGTERM)
	}
	if os.Getenv("MODE") == "descendant" {
		listener, err := net.Listen("tcp4", "127.0.0.1:"+os.Getenv("CHILD_PORT"))
		if err != nil {
			os.Exit(22)
		}
		defer listener.Close()
		for {
			connection, err := listener.Accept()
			if err != nil {
				os.Exit(26)
			}
			connection.Close()
		}
	}
	if os.Getenv("CHILD_PORT") != "" {
		binary, _ := os.Executable()
		cmd := exec.Command(binary, "-test.run=^TestProcessHelper$")
		cmd.Env = append(os.Environ(), "MODE=descendant")
		if cmd.Start() != nil {
			os.Exit(23)
		}
	}
	version, err := os.ReadFile("version.txt")
	if err != nil {
		os.Exit(24)
	}
	server := &http.Server{Addr: "127.0.0.1:" + os.Getenv("PORT"), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/args" {
			w.Write([]byte(strings.Join(os.Args[1:], "|")))
			return
		}
		if string(version) == "bad" {
			w.WriteHeader(503)
		}
		w.Write(version)
	})}
	if err = server.ListenAndServe(); err != nil {
		os.Exit(25)
	}
}

func TestProcessLifecycleEnvironmentArgumentsAndForcedStop(t *testing.T) {
	nonRoot(t)
	root := privatePayload(t)
	if err := root.WriteFile("version.txt", []byte("v1"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PDR_SHOULD_NOT_INHERIT", "secret")
	port := freePort(t)
	spec := helperSpec(t, port)
	spec.Environment = append(spec.Environment, "MODE=ignore")
	spec.Arguments = append(spec.Arguments, "--", "$(touch should-not-exist)", "two words")
	p, err := Start(context.Background(), root, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop() })
	response, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/args", port))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !strings.Contains(string(body), "$(touch should-not-exist)|two words") {
		t.Fatal(string(body), err)
	}
	if _, err = root.Stat("should-not-exist"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("shell interpolation", err)
	}
	results := make(chan Result, 8)
	var stops sync.WaitGroup
	for i := 0; i < 8; i++ {
		stops.Add(1)
		go func() { defer stops.Done(); results <- p.Stop() }()
	}
	stops.Wait()
	close(results)
	r := p.Wait()
	for other := range results {
		if other != r {
			t.Fatal("concurrent stop results differ", other, r)
		}
	}
	if !r.Ready || !r.Forced || !errors.Is(r.Err, context.Canceled) || r.ExitCode != -1 {
		t.Fatal(r)
	}
	if again := p.Stop(); again != r {
		t.Fatal("stop was not idempotent", again, r)
	}
	assertClosed(t, port)
}

func TestProcessStartupFailureCancellationAndDescendants(t *testing.T) {
	nonRoot(t)
	root := privatePayload(t)
	root.WriteFile("version.txt", []byte("bad"), 0600)
	port := freePort(t)
	spec := helperSpec(t, port)
	spec.Health.Attempts = 2
	if p, err := Start(context.Background(), root, spec); p != nil || !errors.Is(err, ErrHealth) {
		if p != nil {
			p.Stop()
		}
		t.Fatal(p, err)
	}
	assertClosed(t, port)
	spec.Environment = append(spec.Environment, "MODE=exit")
	if p, err := Start(context.Background(), root, spec); p != nil || !errors.Is(err, ErrExited) {
		if p != nil {
			p.Stop()
		}
		t.Fatal(p, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Start(ctx, root, spec); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	root.WriteFile("version.txt", []byte("v1"), 0600)
	spec = helperSpec(t, port)
	childPort := freePort(t)
	spec.Environment = append(spec.Environment, "CHILD_PORT="+strconv.Itoa(childPort))
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	p, err := Start(ctx, root, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop() })
	if err = WaitHealthy(ctx, Health{Kind: "tcp", Port: childPort, Timeout: 100 * time.Millisecond, Interval: 10 * time.Millisecond, Attempts: 30}); err != nil {
		t.Fatal(err)
	}
	cancel()
	r := p.Wait()
	if !r.Ready || !errors.Is(r.Err, context.Canceled) {
		t.Fatal(r)
	}
	assertClosed(t, port)
	assertClosed(t, childPort)
}

func TestProcessRejectsInvalidAndRoot(t *testing.T) {
	root := privatePayload(t)
	spec := helperSpec(t, freePort(t))
	for _, mutate := range []func(*Spec){func(s *Spec) { s.Executable = "python" }, func(s *Spec) { s.PayloadExecutable = "../app" }, func(s *Spec) { s.Environment = []string{"KEY=1", "KEY=2"} }, func(s *Spec) { s.Arguments = []string{"secret\x00"} }, func(s *Spec) { s.Health.Port = 0 }} {
		bad := spec
		mutate(&bad)
		if _, err := Start(context.Background(), root, bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if os.Geteuid() == 0 {
		if _, err := Start(context.Background(), root, spec); !errors.Is(err, ErrPrivilege) {
			t.Fatal(err)
		}
	}
}

func TestProcessRejectsNonExecutableAndSpecialFiles(t *testing.T) {
	nonRoot(t)
	root := privatePayload(t)
	spec := helperSpec(t, freePort(t))
	spec.Executable = ""
	spec.PayloadExecutable = "app"
	if err := root.WriteFile("app", []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(context.Background(), root, spec); !errors.Is(err, ErrStart) {
		t.Fatal("script executed implicitly", err)
	}
	if err := syscall.Mkfifo(filepath.Join(root.Name(), "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	spec.PayloadExecutable = ""
	spec.Executable = filepath.Join(root.Name(), "fifo")
	if _, err := Start(context.Background(), root, spec); !errors.Is(err, ErrStart) {
		t.Fatal("special executable accepted", err)
	}
}

func TestProcessParentDeathStopsDirectChild(t *testing.T) {
	nonRoot(t)
	root := privatePayload(t)
	if err := root.WriteFile("version.txt", []byte("v1"), 0600); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	cmd := exec.Command(binary, "-test.run=^TestProcessHelper$")
	cmd.Dir = root.Name()
	cmd.Env = []string{"NT_PDR_PROCESS_HELPER=1", "MODE=supervisor", "PORT=" + strconv.Itoa(port)}
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err = root.Stat("supervisor-ready"); err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatal("supervisor did not become ready", err, output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = WaitHealthy(context.Background(), healthFor(port, "v1")); err != nil {
		t.Fatal(err)
	}
	// Kill only the supervisor, not its child's separate process group.
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err == nil {
		t.Fatal("supervisor was not killed")
	}
	assertClosed(t, port)
}

func TestFileSelectionProcessUpgradeAndFailedStartRollback(t *testing.T) {
	nonRoot(t)
	root := privatePayload(t)
	ctx := context.Background()
	owner := projectfiles.ReleaseOwner{ProjectID: "12345678-1234-1234-1234-123456789abc", UnitID: "22345678-1234-1234-1234-123456789abc"}
	if _, err := projectfiles.InitRelease(ctx, root, owner); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	native, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	startSelected := func(version string) (*Process, error) {
		payload, _, e := projectfiles.OpenCurrent(ctx, root, owner)
		if e != nil {
			return nil, e
		}
		defer payload.Close()
		spec := helperSpec(t, port)
		spec.Executable = ""
		spec.PayloadExecutable = "app"
		spec.Health = healthFor(port, version)
		spec.Health.Attempts = 10
		return Start(ctx, payload, spec)
	}
	var live *Process
	t.Cleanup(func() {
		if live != nil {
			live.Stop()
		}
	})
	for i, version := range []string{"v1", "v2", "bad"} {
		var archive bytes.Buffer
		zw := zip.NewWriter(&archive)
		h := &zip.FileHeader{Name: "app", Method: zip.Deflate}
		h.SetMode(0700)
		w, e := zw.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(native); e != nil {
			t.Fatal(e)
		}
		w, e = zw.Create("version.txt")
		if e != nil {
			t.Fatal(e)
		}
		w.Write([]byte(version))
		if e = zw.Close(); e != nil {
			t.Fatal(e)
		}
		id := fmt.Sprintf("%08x-0000-0000-0000-123456789abc", 100+i)
		receipt, e := projectfiles.Stage(ctx, root, projectfiles.Input{AttemptID: id, ArtifactSHA256: digest(archive.String())}, archive.Bytes())
		if e != nil {
			t.Fatal(e)
		}
		if live != nil {
			live.Stop()
			live = nil
			assertClosed(t, port)
		}
		req := projectfiles.SwitchRequest{RequestID: fmt.Sprintf("%08x-0000-0000-0000-123456789abc", 200+i), Owner: owner, ExpectedRevision: int64(i), Action: "activate", Candidate: &receipt}
		if _, e = projectfiles.SwitchRelease(ctx, root, req); e != nil {
			t.Fatal(e)
		}
		live, e = startSelected(version)
		if version != "bad" {
			if e != nil {
				t.Fatal(version, e)
			}
			continue
		}
		if live != nil || !errors.Is(e, ErrHealth) {
			t.Fatal("bad release started", e)
		}
		assertClosed(t, port)
		rollback := projectfiles.SwitchRequest{RequestID: "99999999-0000-0000-0000-123456789abc", Owner: owner, ExpectedRevision: 3, Action: "rollback"}
		if _, e = projectfiles.SwitchRelease(ctx, root, rollback); e != nil {
			t.Fatal(e)
		}
		live, e = startSelected("v2")
		if e != nil {
			t.Fatal("old version failed to recover", e)
		}
		view, e := projectfiles.InspectRelease(ctx, root, owner)
		if e != nil || view.Revision != 4 {
			t.Fatal(view, e)
		}
	}
}

func TestExternalRuntimeCandidate(t *testing.T) {
	nonRoot(t)
	kind := os.Getenv("PDR_TEST_RUNTIME")
	if kind == "" {
		t.Skip("runtime-specific Docker verification")
	}
	root := privatePayload(t)
	port := freePort(t)
	var executable, script, filename string
	switch kind {
	case "python":
		executable = "/usr/local/bin/python3"
		filename = "app.py"
		script = "import os\nfrom http.server import HTTPServer,BaseHTTPRequestHandler\nclass H(BaseHTTPRequestHandler):\n def do_GET(self):\n  self.send_response(200);self.end_headers();self.wfile.write(b'v1')\n def log_message(self,*a): pass\nHTTPServer(('127.0.0.1',int(os.environ['PORT'])),H).serve_forever()\n"
	case "node":
		executable = "/usr/local/bin/node"
		filename = "app.cjs"
		script = "require('node:http').createServer((q,r)=>r.end('v1')).listen(Number(process.env.PORT),'127.0.0.1');"
	default:
		t.Fatal("unknown runtime")
	}
	if err := root.WriteFile(filename, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Executable: executable, Arguments: []string{filename}, Environment: []string{"PORT=" + strconv.Itoa(port), "PYTHONDONTWRITEBYTECODE=1"}, StartTimeout: 5 * time.Second, StopTimeout: time.Second, Health: healthFor(port, "v1")}
	// Cold interpreter startup on Docker Desktop can exceed the Go helper's
	// 300 ms retry budget. Keep the checks within the declared startup bound.
	spec.Health.Interval = 50 * time.Millisecond
	spec.Health.Attempts = 60
	p, err := Start(context.Background(), root, spec)
	if err != nil {
		t.Fatal(kind, err)
	}
	t.Cleanup(func() { p.Stop() })
	if !p.Stop().Ready {
		t.Fatal("runtime never ready")
	}
	assertClosed(t, port)
	// The directory handle remains usable; execution did not rewrite its files.
	if raw, err := root.ReadFile(filepath.Base(filename)); err != nil || string(raw) != script {
		t.Fatal(err)
	}
}
