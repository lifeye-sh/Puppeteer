//go:build windows

package projectfiles

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/winprivate"
)

var windowsTestOwner = ReleaseOwner{ProjectID: "7143acdf-0edb-44be-a70a-f316e67919d4", UnitID: "2759c6a6-8eec-4a42-b33b-d8a5e193f799"}

func windowsReleaseFixture(t *testing.T) (*os.Root, *windowsReleaseLock, Receipt, Receipt) {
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
	guard, e := tree.Lock(context.Background(), "release.lock")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { guard.Close() })
	locked := &windowsReleaseLock{tree, guard}
	data := treeArchive(t, "目录/v1.exe", "empty/")
	in := treeInput(data)
	r1, e := stageTree(context.Background(), windowsCandidateTree{tree}, in, data)
	if e != nil {
		t.Fatal(e)
	}
	data = treeArchive(t, "目录/v2.exe", "empty/")
	in = treeInput(data)
	in.AttemptID = "7a348007-b75b-4c77-a68f-eec60dd0eaae"
	r2, e := stageTree(context.Background(), windowsCandidateTree{tree}, in, data)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = initWindowsRelease(context.Background(), locked, windowsTestOwner); e != nil {
		t.Fatal(e)
	}
	return root, locked, r1, r2
}
func windowsActivation(r Receipt, revision int64, id string) SwitchRequest {
	return SwitchRequest{RequestID: id, Owner: windowsTestOwner, ExpectedRevision: revision, Action: "activate", Candidate: &r}
}
func TestWindowsPrivateCandidateAndReleaseLifecycle(t *testing.T) {
	root, tree, r1, r2 := windowsReleaseFixture(t)
	ctx := context.Background()
	if e := winprivate.RequireLocalSystem(); e != nil {
		if _, e = InitRelease(ctx, root, windowsTestOwner); !errors.Is(e, winprivate.ErrServiceIdentity) {
			t.Fatal("production machine gate bypassed", e)
		}
		if _, e = Stage(ctx, root, r1.Input, treeArchive(t, "app.exe")); !errors.Is(e, winprivate.ErrServiceIdentity) {
			t.Fatal("production staging gate bypassed", e)
		}
	}
	if _, _, e := openWindowsCurrent(ctx, tree, windowsTestOwner); !errors.Is(e, ErrNoActiveRelease) {
		t.Fatal(e)
	}
	first := windowsActivation(r1, 0, "418058b8-3aac-4109-9a36-c41cdf405d52")
	result, e := switchWindowsTree(ctx, tree, first, nil)
	if e != nil || result.Status != "applied" || result.Revision != 1 {
		t.Fatal(result, e)
	}
	pinned, _, e := openWindowsCurrent(ctx, tree, windowsTestOwner)
	if e != nil {
		t.Fatal(e)
	}
	defer pinned.Close()
	replay, e := switchWindowsTree(ctx, tree, first, nil)
	if e != nil || !replay.Replayed || replay.Revision != 1 {
		t.Fatal(replay, e)
	}
	changed := first
	changed.Candidate = &r2
	if _, e = switchWindowsTree(ctx, tree, changed, nil); !errors.Is(e, ErrConflict) {
		t.Fatal("request substitution", e)
	}
	second := windowsActivation(r2, 1, "3659bf64-05bf-4598-ad41-5c679554bc34")
	if _, e = switchWindowsTree(ctx, tree, second, nil); e != nil {
		t.Fatal(e)
	}
	if _, e = pinned.ReadFile("目录/v1.exe"); e != nil {
		t.Fatal("old reader changed", e)
	}
	current, v, e := openWindowsCurrent(ctx, tree, windowsTestOwner)
	if e != nil || v.Revision != 2 {
		t.Fatal(v, e)
	}
	_, e = current.ReadFile("目录/v2.exe")
	current.Close()
	if e != nil {
		t.Fatal(e)
	}
	rollback := SwitchRequest{RequestID: "e1c99ca2-d222-4374-93b9-d2a19d39eab1", Owner: windowsTestOwner, ExpectedRevision: 2, Action: "rollback"}
	result, e = switchWindowsTree(ctx, tree, rollback, nil)
	if e != nil || result.Current == nil || *result.Current != r1 {
		t.Fatal(result, e)
	}
	wrong := windowsTestOwner
	wrong.UnitID = "8e783245-bfb8-4776-a2cf-99edf0e2a094"
	if _, _, _, e = loadWindowsRelease(tree, wrong); !errors.Is(e, ErrReleaseOwner) {
		t.Fatal("owner bypass", e)
	}
	if e = tree.ReplaceFile("release-state.json", []byte(`{"version":1,"version":1}`)); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e = loadWindowsRelease(tree, windowsTestOwner); !errors.Is(e, ErrIntegrity) {
		t.Fatal("corrupt journal accepted", e)
	}
}

func TestWindowsReleaseProcessDeathReconciliation(t *testing.T) {
	if name := os.Getenv("NT_WINDOWS_RELEASE_CHILD"); name != "" {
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
		guard, e := tree.Lock(context.Background(), "release.lock")
		if e != nil {
			t.Fatal(e)
		}
		defer guard.Close()
		raw, e := tree.ReadFile("fixture-request.json", 8192)
		if e != nil {
			t.Fatal(e)
		}
		var req SwitchRequest
		if json.Unmarshal(raw, &req) != nil {
			t.Fatal("fixture")
		}
		_, e = switchWindowsTree(context.Background(), &windowsReleaseLock{tree, guard}, req, func(point string) error {
			if point == os.Getenv("NT_WINDOWS_RELEASE_CHECKPOINT") {
				if e := tree.CreateAtomicFile("child-ready", []byte(point)); e != nil {
					return e
				}
				for {
					time.Sleep(20 * time.Millisecond)
				}
			}
			return nil
		})
		t.Fatal("child did not suspend", e)
	}
	for _, point := range []string{"intent_synced", "state_renamed", "state_synced"} {
		t.Run(point, func(t *testing.T) {
			root, tree, r1, _ := windowsReleaseFixture(t)
			ctx := context.Background()
			req := windowsActivation(r1, 0, "418058b8-3aac-4109-9a36-c41cdf405d52")
			raw, e := json.Marshal(req)
			if e != nil {
				t.Fatal(e)
			}
			if e = tree.CreateFile("fixture-request.json", raw); e != nil {
				t.Fatal(e)
			}
			if e = tree.guard.Close(); e != nil {
				t.Fatal(e)
			}
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			cmd := exec.Command(exe, "-test.run=^TestWindowsReleaseProcessDeathReconciliation$", "-test.timeout=15s")
			cmd.Env = append(os.Environ(), "NT_WINDOWS_RELEASE_CHILD="+root.Name(), "NT_WINDOWS_RELEASE_CHECKPOINT="+point)
			if e = cmd.Start(); e != nil {
				t.Fatal(e)
			}
			waited := false
			defer func() {
				if !waited {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			deadline := time.Now().Add(8 * time.Second)
			for {
				if _, e = tree.ReadFile("child-ready", 100); e == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("child did not checkpoint", e)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if e = cmd.Process.Kill(); e != nil {
				t.Fatal(e)
			}
			cmd.Wait()
			waited = true
			lockCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			tree.guard, e = tree.Lock(lockCtx, "release.lock")
			if e != nil {
				t.Fatal(e)
			}
			defer tree.guard.Close()
			if _, e = switchWindowsTree(ctx, tree, req, nil); !errors.Is(e, ErrReleasePending) {
				t.Fatal("uncertain switch rerun", e)
			}
			result, e := reconcileWindowsTree(ctx, tree, windowsTestOwner, req.RequestID)
			want := "applied"
			if point == "intent_synced" {
				want = "not_applied"
			}
			if e != nil || result.Status != want || !result.Reconciled || result.Revision != 1 {
				t.Fatal(result, e)
			}
			replay, e := switchWindowsTree(ctx, tree, req, nil)
			if e != nil || !replay.Replayed || replay.Status != want {
				t.Fatal(replay, e)
			}
			if _, _, pending, e := loadWindowsRelease(tree, windowsTestOwner); e != nil || pending != nil {
				t.Fatal(pending, e)
			}
		})
	}
}
