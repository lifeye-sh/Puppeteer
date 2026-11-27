//go:build windows

package projectwindowsjob

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/winprivate"
)

func userStore(t *testing.T, s Scope) (*os.Root, diskStore) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "private")
	if e := winprivate.CreateDirectory(name); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(name)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { root.Close() })
	tree, e := winprivate.OpenUserTree(root)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { tree.Close() })
	raw, _ := json.Marshal(View{Scope: s, Records: []Record{}})
	if e = tree.CreateAtomicFile(journalName, raw); e != nil {
		t.Fatal(e)
	}
	return root, diskStore{tree, s}
}

func TestWindowsJournalDurableReplayAndCorruption(t *testing.T) {
	s, q, _ := fixture(t)
	root, store := userStore(t, s)
	ctx := context.Background()
	lock, e := store.tree.Lock(ctx, "execution.lock")
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	d := &fakeDriver{}
	if _, e = apply(ctx, s, q, store, d, allow); e != nil {
		t.Fatal(e)
	}
	// Reopen the private tree instead of trusting the in-memory completion.
	reopened, e := winprivate.OpenUserTree(root)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	durable := diskStore{reopened, s}
	count := len(d.calls)
	r, e := apply(ctx, s, q, durable, d, allow)
	if e != nil || r.State != projectrunner.Succeeded || len(d.calls) != count {
		t.Fatal(r, e, d.calls)
	}
	if winprivate.RequireLocalSystem() != nil {
		if _, e = Execute(ctx, root, s, next(s, q), allow); !errors.Is(e, winprivate.ErrServiceIdentity) {
			t.Fatal("production identity gate", e)
		}
	}
	raw, e := store.tree.ReadFile(journalName, maxJournalBytes)
	if e != nil {
		t.Fatal(e)
	}
	if e = store.tree.ReplaceFile(journalName, append(raw, ' ')); e != nil {
		t.Fatal(e)
	}
	if _, e = durable.load(); !errors.Is(e, ErrInvalid) {
		t.Fatal("noncanonical journal accepted", e)
	}
}

func TestWindowsJournalProcessDeathBlocksReplay(t *testing.T) {
	if name := os.Getenv("NT_WINDOWS_JOB_CHILD"); name != "" {
		root, e := os.OpenRoot(name)
		if e != nil {
			t.Fatal(e)
		}
		defer root.Close()
		tree, e := winprivate.OpenUserTree(root)
		if e != nil {
			t.Fatal(e)
		}
		defer tree.Close()
		lock, e := tree.Lock(context.Background(), "execution.lock")
		if e != nil {
			t.Fatal(e)
		}
		defer lock.Close()
		raw, e := tree.ReadFile("fixture.json", maxJournalBytes)
		if e != nil {
			t.Fatal(e)
		}
		var input struct {
			Scope   Scope
			Request Request
		}
		if e = json.Unmarshal(raw, &input); e != nil {
			t.Fatal(e)
		}
		d := &fakeDriver{after: func(name string) {
			if name == "install" {
				if e := tree.CreateAtomicFile("child-ready", []byte("install")); e != nil {
					t.Fatal(e)
				}
				for {
					time.Sleep(time.Second)
				}
			}
		}}
		_, e = apply(context.Background(), input.Scope, input.Request, diskStore{tree, input.Scope}, d, allow, digest(input.Request.Files))
		t.Fatal("child unexpectedly returned", e)
	}
	s, q, _ := fixture(t)
	q.Files.Deadline = time.Now().UTC().Add(7 * time.Second)
	root, store := userStore(t, s)
	raw, _ := json.Marshal(struct {
		Scope   Scope
		Request Request
	}{s, q})
	if e := store.tree.CreateAtomicFile("fixture.json", raw); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestWindowsJournalProcessDeathBlocksReplay$", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), "NT_WINDOWS_JOB_CHILD="+root.Name())
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, e = store.tree.ReadFile("child-ready", 64); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not reach durable intent", e)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e = cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	_ = cmd.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	lock, e := store.tree.Lock(ctx, "execution.lock")
	if e != nil {
		t.Fatal("dead process retained lock", e)
	}
	defer lock.Close()
	view, e := store.load()
	if e != nil {
		t.Fatal(e)
	}
	if len(view.Records) != 1 || view.Records[0].State != projectrunner.Running || len(view.Records[0].Steps) != 1 || view.Records[0].Steps[0] != (Step{"install_candidate", "running"}) {
		t.Fatal(view)
	}
	if visible(view).Records[0].State != projectrunner.Unknown {
		t.Fatal("interrupted execution reported as running")
	}
	prepared := PreparedExecution{PreparationQuery{q.Files, digest(q.Files)}, q.Desired.ConfigSHA256, q.Desired.Publication.ManifestSHA256}
	if _, e = inspectPreparedExecution(ctx, s, prepared, store, allow); e != nil {
		t.Fatal("process death lost preparation binding", e)
	}
	d := &fakeDriver{}
	if _, e = apply(ctx, s, q, store, d, allow); !errors.Is(e, ErrUnknown) || len(d.calls) != 0 {
		t.Fatal("replayed interrupted effect", e, d.calls)
	}
	if _, e = apply(ctx, s, next(s, q), store, d, allow); !errors.Is(e, ErrUnknown) || len(d.calls) != 0 {
		t.Fatal("successor bypassed interruption", e, d.calls)
	}
	if wait := time.Until(q.Files.Deadline) + 10*time.Millisecond; wait > 0 {
		time.Sleep(wait)
	}
	recovery, cancelRecovery := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelRecovery()
	resolved, e := recoverExecution(recovery, s, q.Query(), store, &fakeRecovery{}, allow)
	if e != nil || resolved.Resolution == nil || resolved.Resolution.State != "absent" || resolved.State != projectrunner.Failed {
		t.Fatal(resolved, e)
	}
	fresh := next(s, q)
	fresh.Files.IssuedAt = time.Now().UTC().Add(-time.Second)
	fresh.Files.Deadline = fresh.Files.IssuedAt.Add(time.Minute)
	result, e := apply(recovery, s, fresh, store, d, allow)
	if e != nil || result.State != projectrunner.Succeeded {
		t.Fatal("new attempt after read-only recovery", result, e)
	}
}
