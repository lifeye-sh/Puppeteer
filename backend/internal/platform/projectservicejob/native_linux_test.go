//go:build linux

package projectservicejob

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/google/uuid"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectenvironment"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strconv"
	"syscall"
	"testing"
	"time"
)

type bootFixture struct {
	Root    string
	Scope   Scope
	Current Version
}

const bootPath = "/var/lib/nt-pdr-servicejob-fixture.json"

func requireDisposableSystemd(t *testing.T) {
	t.Helper()
	if os.Getenv("NT_PDR_SERVICEJOB_TEST") != "1" {
		t.Skip("requires an explicitly selected disposable systemd target")
	}
	if os.Getenv("container") != "docker" {
		marker, err := os.ReadFile("/etc/nt-pdr-disposable-vm")
		if os.Getenv("NT_PDR_DISPOSABLE_VM") != "1" || err != nil || string(marker) != "pdr-systemd-v1\n" {
			t.Skip("requires disposable systemd container or marked test VM")
		}
		if err := exec.Command("systemd-detect-virt", "--vm", "--quiet").Run(); err != nil {
			t.Fatal("native test requested outside a virtual machine")
		}
	}
	if os.Geteuid() != 0 {
		t.Fatal("test target requires root")
	}
}
func TestServiceApplication(t *testing.T) {
	for i, arg := range os.Args {
		if arg == "pdr-servicejob-app" {
			port, version := os.Args[i+1], os.Args[i+2]
			directory := os.Getenv("STATE_DIRECTORY")
			if directory == "" {
				t.Fatal("missing data directory")
			}
			counter := filepath.Join(directory, "starts")
			raw, e := os.ReadFile(counter)
			n := 0
			if e == nil {
				n, e = strconv.Atoi(string(raw))
			} else if os.IsNotExist(e) {
				e = nil
			}
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(counter, []byte(strconv.Itoa(n+1)), 0600); e != nil {
				t.Fatal(e)
			}
			server := http.Server{Addr: "127.0.0.1:" + port, ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Test-UID", strconv.Itoa(os.Getuid()))
				if os.Getenv("PDR_SERVICE_ENV") != serviceEnvironmentValue(version) {
					w.WriteHeader(503)
				}
				_, _ = io.WriteString(w, version)
			})}
			if e := server.ListenAndServe(); e != nil {
				t.Fatal(e)
			}
			return
		}
	}
	t.Skip("service child only")
}
func serviceZIP(t *testing.T) []byte {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	var b bytes.Buffer
	writer := zip.NewWriter(&b)
	header := &zip.FileHeader{Name: "app", Method: zip.Deflate}
	header.SetMode(0755)
	entry, e := writer.CreateHeader(header)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = entry.Write(data); e != nil {
		t.Fatal(e)
	}
	if e = writer.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func sha(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func checkVersion(t *testing.T, port int, want string) {
	t.Helper()
	client := http.Client{Timeout: time.Second}
	response, e := client.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/health")
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	body, e := io.ReadAll(response.Body)
	if e != nil || response.StatusCode != 200 || string(body) != want || response.Header.Get("X-Test-UID") != "65534" {
		t.Fatal(string(body), response.Header, e)
	}
}
func TestNativeServiceJobUpgradeHealthRollback(t *testing.T) {
	requireDisposableSystemd(t)
	root, s, q, _ := fixture(t)
	s.PublicationParent = "/opt/nt-pdr-servicejob-" + uuid.NewString()
	s.User = "nobody"
	s.Group = "nogroup"
	u, e := user.Lookup(s.User)
	if e != nil {
		t.Fatal(e)
	}
	g, e := user.LookupGroup(s.Group)
	if e != nil {
		t.Fatal(e)
	}
	uid, e := strconv.ParseUint(u.Uid, 10, 32)
	if e != nil {
		t.Fatal(e)
	}
	gid, e := strconv.ParseUint(g.Gid, 10, 32)
	if e != nil {
		t.Fatal(e)
	}
	s.UID = uint32(uid)
	s.GID = uint32(gid)
	// Use a separate empty root because the fixture initialized a different scope.
	private := "/var/lib/nt-pdr servicejob %-" + uuid.NewString()
	if e = os.Mkdir(private, 0700); e != nil {
		t.Fatal(e)
	}
	root, e = os.OpenRoot(private)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if e = os.Mkdir(s.PublicationParent, 0755); e != nil {
		t.Fatal(e)
	}
	if _, e = Init(context.Background(), root, s); e != nil {
		t.Fatal(e)
	}
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	data := serviceZIP(t)
	q.Files.ArtifactSHA256 = sha(data)
	q.Files.ArtifactSize = int64(len(data))
	q.Files.Deadline = time.Now().UTC().Add(3 * time.Minute)
	q.Spec.PersistentData = true
	q.Spec.User = s.User
	q.Spec.Group = s.Group
	q.Spec.Executable = s.PublicationParent + "/current/app"
	q.Spec.WorkingDirectory = s.PublicationParent + "/current"
	q.Spec.Arguments = []string{"-test.run=^TestServiceApplication$", "-test.timeout=0", "--", "pdr-servicejob-app", strconv.Itoa(port), "v1"}
	q.Health = projectprocess.Health{Kind: "http", Port: port, Path: "/health", ExpectedStatus: 200, BodySHA256: sha([]byte("v1")), Timeout: time.Second, Interval: 100 * time.Millisecond, Attempts: 10}
	guard := func(context.Context) error { return nil }
	ctx := context.Background()
	firstEnvironment := bindServiceEnvironment(t, &q, "v1")
	defer clear(firstEnvironment)
	first, e := ExecuteWithEnvironment(ctx, root, s, q, data, firstEnvironment, guard)
	if e != nil || first.State != projectrunner.Succeeded {
		t.Fatal(first, e)
	}
	checkVersion(t, port, "v1")
	second := next(q, 1, data)
	second.Spec.Arguments = append([]string{}, q.Spec.Arguments...)
	second.Spec.Arguments[len(second.Spec.Arguments)-1] = "v2"
	second.Health.BodySHA256 = sha([]byte("deliberately-wrong"))
	second.Health.Attempts = 2
	secondEnvironment := bindServiceEnvironment(t, &second, "v2")
	defer clear(secondEnvironment)
	failed, e := ExecuteWithEnvironment(ctx, root, s, second, data, secondEnvironment, guard)
	if e != nil || failed.State != projectrunner.Failed || failed.Reason != "health_failed_rolled_back" || failed.Current.Definition != first.Current.Definition {
		t.Fatal(failed, e)
	}
	checkVersion(t, port, "v1")
	third := next(second, 2, data)
	third.Health.BodySHA256 = sha([]byte("v2"))
	third.Health.Attempts = 10
	thirdEnvironment := bindServiceEnvironment(t, &third, "v2")
	defer clear(thirdEnvironment)
	done, e := ExecuteWithEnvironment(ctx, root, s, third, data, thirdEnvironment, guard)
	if e != nil || done.State != projectrunner.Succeeded {
		t.Fatal(done, e)
	}
	checkVersion(t, port, "v2")
	before, e := projectsystemd.Inspect(ctx, done.Current.Definition)
	if e != nil {
		t.Fatal(e)
	}
	replay, e := ExecuteWithEnvironment(ctx, root, s, third, data, thirdEnvironment, guard)
	if e != nil || replay.Revision != 3 {
		t.Fatal(replay, e)
	}
	after, e := projectsystemd.Inspect(ctx, done.Current.Definition)
	if e != nil || after.InvocationID != before.InvocationID {
		t.Fatal("replay restarted service", after, e)
	}
	raw, e := json.Marshal(bootFixture{Root: private, Scope: s, Current: *done.Current})
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(bootPath, raw, 0600); e != nil {
		t.Fatal(e)
	}
	// Kill retirement after removing the old public tree but before private
	// candidate/environment deletion and completion persistence.
	executable, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	child := exec.Command(executable, "-test.run=^TestNativeServiceJobPruneChild$", "-test.v")
	child.Env = append(os.Environ(), "NT_PDR_PRUNE_CHILD=1")
	childOutput, childErr := child.CombinedOutput()
	if childErr == nil || child.ProcessState == nil {
		t.Fatal("retirement child not killed", childErr)
	}
	status, ok := child.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatal("unexpected retirement child result", childErr, string(childOutput))
	}
	dir, e := lock(ctx, root)
	if e != nil {
		t.Fatal(e)
	}
	j, e := read(root, s)
	if e != nil || len(j.PendingPrune) != 1 || len(j.PrunedIDs) != 0 {
		dir.Close()
		t.Fatal("retirement intent missing", e)
	}
	if _, e = os.Stat(failed.Desired.Spec.EnvironmentFile); e != nil {
		dir.Close()
		t.Fatal("expected partial retirement", e)
	}
	if e = pruneVersions(ctx, root, dir, &j, 1, func() error { return nil }); e != nil {
		dir.Close()
		t.Fatal("retirement recovery", e)
	}
	dir.Close()
	if len(j.PendingPrune) != 0 || len(j.PrunedIDs) != 1 || j.PrunedIDs[0] != second.Files.Binding.RequestID {
		t.Fatal("wrong retired version")
	}
	if _, e = os.Stat(failed.Desired.Spec.EnvironmentFile); !os.IsNotExist(e) {
		t.Fatal("retired environment remains", e)
	}
	if e = (nativeDriver{}).Verify(ctx, s, *first.Current); e != nil {
		t.Fatal("rollback version removed", e)
	}
	if e = (nativeDriver{}).Verify(ctx, s, *done.Current); e != nil {
		t.Fatal("current version removed", e)
	}
	checkVersion(t, port, "v2")
	count, e := os.ReadFile(filepath.Join(s.identity().StateDirectory(), "starts"))
	if e != nil || string(count) != "4" {
		t.Fatal("data lost across deployment/rollback/retirement", string(count), e)
	}
	if filepath.Clean(done.Current.Spec.WorkingDirectory) == q.Spec.WorkingDirectory {
		t.Fatal("logical path not resolved")
	}
	// Start an already active unit, restart it, then stop it. Together with the
	// upgrade fixture this stays inside the manager's 5 starts/minute policy.
	for i, action := range []string{"start", "restart", "stop"} {
		op := operationFixture(done, action, int64(i), int64(i+4))
		r, e := ExecuteOperation(ctx, root, s, op, guard)
		if e != nil || r.State != projectrunner.Succeeded {
			t.Fatal("native service operation", action, r, e)
		}
		before, e := projectsystemd.Inspect(ctx, done.Current.Definition)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = ExecuteOperation(ctx, root, s, op, guard); e != nil {
			t.Fatal(e)
		}
		after, e := projectsystemd.Inspect(ctx, done.Current.Definition)
		if e != nil || after.InvocationID != before.InvocationID {
			t.Fatal("operation replay repeated effect", e)
		}
		if action != "stop" {
			checkVersion(t, port, "v2")
		}
	}
}

func serviceEnvironmentValue(version string) string { return version + " $HOME %n \" 中文 \\" }
func TestNativeServiceJobPruneChild(t *testing.T) {
	if os.Getenv("NT_PDR_PRUNE_CHILD") != "1" {
		t.Skip("retirement crash child only")
	}
	requireDisposableSystemd(t)
	raw, e := os.ReadFile(bootPath)
	if e != nil {
		t.Fatal(e)
	}
	var fixture bootFixture
	if e = json.Unmarshal(raw, &fixture); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(fixture.Root)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	ctx := context.Background()
	dir, e := lock(ctx, root)
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	j, e := read(root, fixture.Scope)
	if e != nil {
		t.Fatal(e)
	}
	remove := func(ctx context.Context, _ *os.Root, s Scope, v Version) error {
		published, e := os.OpenRoot(filepath.Join(s.PublicationParent, s.binding().Directory()))
		if e != nil {
			return e
		}
		defer published.Close()
		if e = projectpublish.RemoveRetired(ctx, published, v.Publication); e != nil {
			return e
		}
		return syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	if e = pruneWith(ctx, root, dir, &j, 1, func() error { return nil }, verifyRetirement, remove); e != nil {
		t.Fatal(e)
	}
	t.Fatal("retirement did not reach kill point")
}
func bindServiceEnvironment(t *testing.T, q *Request, version string) []byte {
	t.Helper()
	raw, e := projectenvironment.Encode([]projectenvironment.Variable{{Name: "PDR_SERVICE_ENV", Value: serviceEnvironmentValue(version)}})
	if e != nil {
		t.Fatal(e)
	}
	q.EnvironmentSize = int64(len(raw))
	q.EnvironmentSHA256, e = projectenvironment.Digest(q.Files.Binding.RequestID, raw)
	if e != nil {
		t.Fatal(e)
	}
	return raw
}
func TestNativeServiceJobAfterRestart(t *testing.T) {
	requireDisposableSystemd(t)
	if os.Getenv("NT_PDR_SERVICEJOB_RESTART") != "1" {
		t.Skip("restart pass only")
	}
	raw, e := os.ReadFile(bootPath)
	if e != nil {
		t.Fatal(e)
	}
	var f bootFixture
	if e = json.Unmarshal(raw, &f); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(f.Root)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	view, e := Inspect(context.Background(), root, f.Scope)
	if e != nil || view.Revision != 3 || view.Records[2].State != projectrunner.Succeeded {
		t.Fatal(view, e)
	}
	if e = (nativeDriver{}).Verify(context.Background(), f.Scope, f.Current); e != nil {
		t.Fatal(e)
	}
	life, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if e = (nativeDriver{}).Health(life, f.Current); e != nil {
		t.Fatal(e)
	}
	checkVersion(t, f.Current.Health.Port, "v2")
	count, e := os.ReadFile(filepath.Join(f.Scope.identity().StateDirectory(), "starts"))
	if e != nil || string(count) != "6" {
		t.Fatal("data lost across manager reboot", string(count), e)
	}
}
