//go:build linux

package projectsystemd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectprocess"
)

type appResponse struct {
	Version   string
	Args      []string
	UID       int
	Directory string
}
type bootRecord struct {
	Spec         Spec
	InvocationID string
	Port         int
}

const bootRecordPath = "/var/lib/nt-pdr-systemd-acceptance.json"

func requireContainer(t *testing.T) {
	t.Helper()
	if os.Getenv("NT_PDR_SYSTEMD_TEST") != "1" || os.Getenv("container") != "docker" {
		t.Skip("requires disposable systemd acceptance container")
	}
	if os.Geteuid() != 0 {
		t.Fatal("adapter test requires root in the disposable container")
	}
}
func ctl(t *testing.T, args ...string) {
	t.Helper()
	if raw, err := exec.Command("/usr/bin/systemctl", args...).CombinedOutput(); err != nil {
		t.Fatal("fixture systemctl", string(raw), err)
	}
}
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return p
}
func appArgs(port int, version string) []string {
	return []string{"-test.run=^TestSystemdApp$", "--", "pdr-systemd-app", strconv.Itoa(port), version, "$HOME", "${USER}", "%n", "two words", "", `a"b`, `a\b`, "; touch /tmp/nt-pdr-never"}
}
func TestSystemdApp(t *testing.T) {
	i := -1
	for n, arg := range os.Args {
		if arg == "pdr-systemd-app" {
			i = n
			break
		}
	}
	if i < 0 {
		t.Skip("service child helper")
	}
	port, version := os.Args[i+1], os.Args[i+2]
	if version == "from-file" {
		content, err := os.ReadFile("version.txt")
		if err != nil {
			os.Exit(14)
		}
		version = string(content)
		if err = os.WriteFile("version.txt", []byte("tampered"), 0600); err == nil {
			os.Exit(15)
		}
	}
	if version == "ignore" {
		signal.Ignore(syscall.SIGTERM)
	}
	cwd, err := os.Getwd()
	if err != nil {
		os.Exit(12)
	}
	response := appResponse{version, os.Args[i+3:], os.Geteuid(), cwd}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if version == "bad" {
			w.WriteHeader(503)
		}
		json.NewEncoder(w).Encode(response)
	})
	if err = http.ListenAndServe("127.0.0.1:"+port, h); err != nil {
		os.Exit(13)
	}
}
func healthy(t *testing.T, port int, version string) {
	healthyDirectory(t, port, version, fixtureSpec().WorkingDirectory)
}
func healthyDirectory(t *testing.T, port int, version, directory string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := projectprocess.Health{Kind: "http", Port: port, Path: "/health", ExpectedStatus: 200, Timeout: time.Second, Interval: 50 * time.Millisecond, Attempts: 60}
	if err := projectprocess.WaitHealthy(ctx, h); err != nil {
		t.Fatal("application readiness", err)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	r, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var got appResponse
	if err = json.NewDecoder(r.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	expected := appArgs(port, version)[5:]
	if got.Version != version || got.UID == 0 || got.Directory != directory || strings.Join(got.Args, "\x00") != strings.Join(expected, "\x00") {
		t.Fatal("wrong application, account, directory or literal arguments", got, expected)
	}
}

func TestSystemdLifecycleAndRollback(t *testing.T) {
	requireContainer(t)
	ctx := context.Background()
	s := fixtureSpec()
	port := freePort(t)
	s.Arguments = appArgs(port, "v1")
	if err := os.MkdirAll(s.WorkingDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(s.Executable, raw, 0755); err != nil {
		t.Fatal(err)
	}
	d, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	verifyDir := t.TempDir()
	verifyPath := filepath.Join(verifyDir, s.Identity.ServiceName())
	if err = os.WriteFile(verifyPath, []byte(d.Content), 0644); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/usr/bin/systemd-analyze", "verify", verifyPath).CombinedOutput(); err != nil {
		t.Fatal("native unit parser", string(output), err)
	}
	r, err := Install(ctx, s)
	if err != nil {
		t.Fatal("install", err)
	}
	if again, e := Install(ctx, s); e != nil || again != r {
		t.Fatal("install replay", again, e)
	}
	state, err := Inspect(ctx, r)
	if err != nil || !quiet(state) || state.UnitFileState != "disabled" {
		t.Fatal(state, err)
	}
	state, err = Start(ctx, r)
	if err != nil {
		t.Fatal("start", state, err)
	}
	healthy(t, port, "v1")
	if _, err = Replace(ctx, r, s); !errors.Is(err, ErrBusy) {
		t.Fatal("live definition changed", err)
	}
	// systemd, not the caller process, must recover a crashed service.
	before := state.InvocationID
	ctl(t, "kill", "--kill-whom=main", "--signal=KILL", r.Identity.ServiceName())
	deadline := time.Now().Add(8 * time.Second)
	for {
		state, err = Inspect(ctx, r)
		if err == nil && state.NRestarts >= 1 && state.InvocationID != "" && state.InvocationID != before && state.ActiveState == "active" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("systemd did not restart application", state, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	healthy(t, port, "v1")
	if _, err = Stop(ctx, r); err != nil {
		t.Fatal(err)
	}
	s.Arguments = appArgs(port, "v2")
	v2spec := s
	v2, err := Replace(ctx, r, s)
	if err != nil {
		t.Fatal("replace", err)
	}
	if _, err = Start(ctx, r); !errors.Is(err, ErrConflict) {
		t.Fatal("old receipt started changed definition", err)
	}
	if _, err = Start(ctx, v2); err != nil {
		t.Fatal(err)
	}
	healthy(t, port, "v2")
	if _, err = Stop(ctx, v2); err != nil {
		t.Fatal(err)
	}
	s.Arguments = appArgs(port, "bad")
	bad, err := Replace(ctx, v2, s)
	if err != nil {
		t.Fatal(err)
	}
	wrong := bad
	wrong.Identity.ProjectID = "33333333-1234-1234-1234-123456789abc"
	if _, err = Start(ctx, wrong); !errors.Is(err, ErrConflict) {
		t.Fatal("another project adopted unit", err)
	}
	if _, err = Start(ctx, bad); err != nil {
		t.Fatal(err)
	}
	h := projectprocess.Health{Kind: "http", Port: port, Path: "/health", ExpectedStatus: 200, Timeout: time.Second, Interval: 50 * time.Millisecond, Attempts: 3}
	if err = projectprocess.WaitHealthy(ctx, h); !errors.Is(err, projectprocess.ErrHealth) {
		t.Fatal("bad release became healthy", err)
	}
	if _, err = Stop(ctx, bad); err != nil {
		t.Fatal(err)
	}
	restored, err := Replace(ctx, bad, v2spec)
	if err != nil {
		t.Fatal("restore definition", err)
	}
	state, err = Start(ctx, restored)
	if err != nil {
		t.Fatal(err)
	}
	healthy(t, port, "v2")
	state, err = SetEnabled(ctx, restored, true)
	if err != nil || state.UnitFileState != "enabled" {
		t.Fatal(state, err)
	}
	data, _ := json.Marshal(bootRecord{v2spec, state.InvocationID, port})
	if err = os.WriteFile(bootRecordPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	// Leave only this owned service running for the driver to restart the
	// disposable container and verify actual boot enablement separately.
}

func TestSystemdRejectsUnownedAndModifiedDefinitions(t *testing.T) {
	requireContainer(t)
	s := fixtureSpec()
	s.Identity.Name = "guard"
	s.Arguments = appArgs(freePort(t), "v1")
	ctx := context.Background()
	d, _ := Render(s)
	file := unitDirectory + "/" + s.Identity.ServiceName()
	foreign := []byte("[Service]\nExecStart=/bin/true\n")
	if err := os.WriteFile(file, foreign, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(ctx, s); !errors.Is(err, ErrConflict) {
		t.Fatal("pre-existing unit was adopted", err)
	}
	if raw, err := os.ReadFile(file); err != nil || string(raw) != string(foreign) {
		t.Fatal("foreign unit changed", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	ctl(t, "daemon-reload")
	r, err := Install(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, []byte(d.Content+"\n# external edit\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = Start(ctx, r); !errors.Is(err, ErrConflict) {
		t.Fatal("tampered definition accepted", err)
	}
	if err = os.WriteFile(file, []byte(d.Content), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = Reload(ctx, r); err != nil {
		t.Fatal(err)
	}
	dropin := file + ".d"
	if err = os.Mkdir(dropin, 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dropin+"/override.conf", []byte("[Service]\nRestart=always\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ctl(t, "daemon-reload")
	if _, err = Start(ctx, r); !errors.Is(err, ErrExternal) {
		t.Fatal("external override accepted", err)
	}
	if err = os.Remove(dropin + "/override.conf"); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(dropin); err != nil {
		t.Fatal(err)
	}
	ctl(t, "daemon-reload")
	if _, err = Inspect(ctx, r); err != nil {
		t.Fatal(err)
	}
}

func TestSystemdAfterContainerRestart(t *testing.T) {
	if os.Getenv("NT_PDR_SYSTEMD_RESTART_CHECK") != "1" {
		t.Skip("driver runs this after container restart")
	}
	requireContainer(t)
	raw, err := os.ReadFile(bootRecordPath)
	if err != nil {
		t.Fatal(err)
	}
	var record bootRecord
	if err = json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	d, err := Render(record.Spec)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	state, err := Inspect(ctx, d.Receipt)
	if err != nil || state.UnitFileState != "enabled" || state.ActiveState != "active" || state.InvocationID == record.InvocationID || state.InvocationID == "" {
		t.Fatal("boot service did not recover", state, err)
	}
	healthy(t, record.Port, "v2")
	if _, err = SetEnabled(ctx, d.Receipt, false); err != nil {
		t.Fatal(err)
	}
	if _, err = Stop(ctx, d.Receipt); err != nil {
		t.Fatal(err)
	}
}

func TestSystemdStopTimeoutRequiresInspection(t *testing.T) {
	requireContainer(t)
	s := fixtureSpec()
	s.Identity.Name = "stop-timeout"
	port := freePort(t)
	s.Arguments = appArgs(port, "ignore")
	ctx := context.Background()
	r, err := Install(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Start(ctx, r); err != nil {
		t.Fatal(err)
	}
	healthy(t, port, "ignore")
	limited, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	_, err = Stop(limited, r)
	cancel()
	if !errors.Is(err, ErrUncertain) {
		t.Fatal("manager job incorrectly reported a definite result", err)
	}
	if _, err = Start(ctx, r); !errors.Is(err, ErrBusy) {
		t.Fatal("started during unresolved stop job", err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		s, e := Inspect(ctx, r)
		if e == nil && quiet(s) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stop job did not settle", s, e)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Re-inspection resolves the observed state; it does not reissue the job.
	if _, err = Stop(ctx, r); err != nil {
		t.Fatal(err)
	}
}

func TestSystemdPythonRuntime(t *testing.T) {
	requireContainer(t)
	s := fixtureSpec()
	s.Identity.Name = "python"
	s.Executable = "/usr/local/bin/python3"
	port := freePort(t)
	s.Arguments = []string{"-B", "app.py", strconv.Itoa(port)}
	if err := os.MkdirAll(s.WorkingDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	script := "import sys\nfrom http.server import BaseHTTPRequestHandler,HTTPServer\nclass Handler(BaseHTTPRequestHandler):\n def do_GET(self):\n  self.send_response(200);self.end_headers();self.wfile.write(b'python-systemd')\n def log_message(self,*args): pass\nHTTPServer(('127.0.0.1',int(sys.argv[1])),Handler).serve_forever()\n"
	if err := os.WriteFile(filepath.Join(s.WorkingDirectory, "app.py"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r, err := Install(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Start(ctx, r); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Stop(context.Background(), r) })
	h := projectprocess.Health{Kind: "http", Port: port, Path: "/health", ExpectedStatus: 200, BodySHA256: digest([]byte("python-systemd")), Timeout: time.Second, Interval: 50 * time.Millisecond, Attempts: 60}
	if err = projectprocess.WaitHealthy(ctx, h); err != nil {
		t.Fatal(err)
	}
	if _, err = Stop(ctx, r); err != nil {
		t.Fatal(err)
	}
}
