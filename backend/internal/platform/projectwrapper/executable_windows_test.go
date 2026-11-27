//go:build windows

package projectwrapper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/winprivate"
	"runtime"
	"testing"
)

func TestWindowsWrapperProvisioningPinsBinaryAndUnit(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	if e = validateExecutable(raw, hash, runtime.GOARCH); e != nil {
		t.Fatal(e)
	}
	other := "arm64"
	if runtime.GOARCH == other {
		other = "amd64"
	}
	if e = validateExecutable(raw, hash, other); !errors.Is(e, ErrInvalid) {
		t.Fatal("architecture mismatch", e)
	}
	altered := append([]byte{}, raw...)
	altered[len(altered)-1] ^= 1
	if e = validateExecutable(altered, hash, runtime.GOARCH); !errors.Is(e, ErrIntegrity) {
		t.Fatal("changed binary", e)
	}
	name := filepath.Join(t.TempDir(), "public")
	if e = winprivate.CreateUserPublicationRoot(name); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(name)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	base, e := winprivate.OpenUserPublicationRoot(root)
	if e != nil {
		t.Fatal(e)
	}
	defer base.Close()
	binding := projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: "7143acdf-0edb-44be-a70a-f316e67919d4", UnitID: "2759c6a6-8eec-4a42-b33b-d8a5e193f799"}, ReaderSID: "S-1-5-80-1-2-3-4-5"}
	unit, e := base.CreateUnit(binding.Directory(), binding.ReaderSID)
	if e != nil {
		t.Fatal(e)
	}
	bound, _ := json.Marshal(binding)
	if e = unit.CreateFile(".binding.json", bound); e != nil {
		unit.Close()
		t.Fatal(e)
	}
	if e = unit.Close(); e != nil {
		t.Fatal(e)
	}
	path, e := publishExecutable(context.Background(), base, binding, raw)
	if e != nil {
		t.Fatal(e)
	}
	if path != filepath.Join(name, binding.Directory(), "nt-app-runner.exe") {
		t.Fatal(path)
	}
	unit, e = base.OpenUnit(binding.Directory(), binding.ReaderSID)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := unit.ReadFile("nt-app-runner.exe", MaxExecutableBytes)
	unit.Close()
	if e != nil || sha256.Sum256(saved) != sum {
		t.Fatal("persisted binary changed", e)
	}
	if _, e = publishExecutable(context.Background(), base, binding, raw); !errors.Is(e, os.ErrExist) {
		t.Fatal("overwrote binary", e)
	}
	if again, err := ensureExecutable(context.Background(), base, binding, raw); err != nil || again != path {
		t.Fatal("identical provisioning retry", again, err)
	}
	if _, err := ensureExecutable(context.Background(), base, binding, altered); !errors.Is(err, ErrIntegrity) {
		t.Fatal("retry replaced different wrapper", err)
	}
	wrong := binding
	wrong.Owner.ProjectID = "8143acdf-0edb-44be-a70a-f316e67919d4"
	if _, err := ensureExecutable(context.Background(), base, wrong, raw); !errors.Is(err, ErrIntegrity) {
		t.Fatal("retry adopted another binding", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ensureExecutable(canceled, base, binding, raw); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
	unit, e = base.OpenUnit(binding.Directory(), binding.ReaderSID)
	if e != nil {
		t.Fatal(e)
	}
	after, err := unit.ReadFile("nt-app-runner.exe", MaxExecutableBytes)
	unit.Close()
	if err != nil || sha256.Sum256(after) != sum {
		t.Fatal("rejected retry changed file", err)
	}
	if winprivate.RequireLocalSystem() != nil {
		if _, err := EnsureExecutable(context.Background(), root, binding, raw, hash); !errors.Is(err, winprivate.ErrServiceIdentity) {
			t.Fatal("retry bypassed production identity gate", err)
		}
		if _, e = PublishExecutable(context.Background(), root, binding, raw, hash); !errors.Is(e, winprivate.ErrServiceIdentity) {
			t.Fatal("production identity gate", e)
		}
	}
}
