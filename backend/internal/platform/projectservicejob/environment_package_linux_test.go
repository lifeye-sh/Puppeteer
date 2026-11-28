//go:build linux

package projectservicejob

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"syscall"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectrunner"
)

func TestIsolatedRuntimePackage(t *testing.T) {
	if os.Getenv("NT_PDR_ENV_PACKAGE_TEST") != "1" || os.Geteuid() != 0 {
		t.Skip("requires isolated root Linux test container")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("requires disposable container")
	}
	ctx := context.Background()
	_, s, q, _ := fixture(t)
	group, err := user.LookupGroupId("65534")
	if err != nil {
		t.Fatal(err)
	}
	public, err := os.MkdirTemp("/opt", "nt-env-package-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(public)
	if err = os.Chmod(public, 0755); err != nil {
		t.Fatal(err)
	}
	private := t.TempDir()
	if err = os.Chmod(private, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(private)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s.EnvironmentOnly = true
	s.PublicationParent = public
	s.UID = 65534
	s.GID = 65534
	s.User = "nobody"
	s.Group = group.Name
	if _, err = Init(ctx, root, s); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile("/bin/busybox")
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	h := &zip.FileHeader{Name: "bin/busybox", Method: zip.Deflate}
	h.SetMode(0755)
	f, err := z.CreateHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(binary); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	q = next(q, 0, data.Bytes())
	q.EnvironmentOnly = true
	q.Enabled = false
	q.Spec.Identity = s.identity()
	q.Spec.User = s.User
	q.Spec.Group = s.Group
	q.Spec.WorkingDirectory = public + "/current"
	q.Spec.Executable = q.Spec.WorkingDirectory + "/bin/busybox"
	guard := func(context.Context) error { return nil }
	for i := 0; i < 2; i++ {
		out, err := Execute(ctx, root, s, q, data.Bytes(), guard)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := out.Receipt(s)
		if err != nil || out.Installed != nil || out.Current != nil || len(rc.Steps) != 2 || rc.DefinitionSHA256 != "" || rc.State != projectrunner.Succeeded {
			t.Fatal(rc, err)
		}
	}
	if _, err := Confirm(ctx, root, s, q); err != nil {
		t.Fatal(err)
	}
	runtime := q.PreparedExecutable(s)
	if e := runtimeAccessible(runtime, s.GID); e != nil {
		t.Fatal(e)
	}
	if e := runtimeAccessible(runtime, 12345); e == nil {
		t.Fatal("different group gained executable access")
	}
	cmd := exec.Command(runtime, "id", "-u")
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: s.UID, Gid: s.GID}}
	got, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(got)) != "65534" {
		t.Fatal(string(got), err)
	}
	view, err := Inspect(ctx, root, s)
	if err != nil || view.Revision != 1 {
		t.Fatal(view.Revision, err)
	}
	wrong := q
	wrong.EnvironmentOnly = false
	if wrong.Validate(s) == nil {
		t.Fatal("package-only scope accepted service execution")
	}
	second := next(q, 1, data.Bytes())
	second.Files.Deadline = time.Now().UTC().Add(time.Minute)
	if _, err := Execute(ctx, root, s, second, data.Bytes(), guard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(runtime); err != nil {
		t.Fatal("pinned runtime removed", err)
	}
}
