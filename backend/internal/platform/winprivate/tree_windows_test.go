//go:build windows

package winprivate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPrivateTreeLockAndAtomicMetadata(t *testing.T) {
	tree, dir := fixtureTree(t)
	lock, e := tree.Lock(context.Background(), "release.lock")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if second, e := tree.Lock(ctx, "release.lock"); !errors.Is(e, context.DeadlineExceeded) {
		if second != nil {
			second.Close()
		}
		t.Fatal("lock bypassed", e)
	}
	if e = tree.ReplaceFile("release.lock", nil); e == nil {
		t.Fatal("held lock replaced")
	}
	if e = tree.RemoveFile("release.lock"); e == nil {
		t.Fatal("held lock deleted")
	}
	if e = lock.Close(); e != nil {
		t.Fatal(e)
	}
	lock, e = tree.Lock(context.Background(), "release.lock")
	if e != nil {
		t.Fatal(e)
	}
	lock.Close()
	if e = tree.CreateAtomicFile("state.json", []byte("complete")); e != nil {
		t.Fatal(e)
	}
	if e = tree.CreateAtomicFile("state.json", []byte("overwrite")); e == nil {
		t.Fatal("atomic create replaced existing state")
	}
	raw, e := tree.ReadFile("state.json", 100)
	if e != nil || string(raw) != "complete" {
		t.Fatal(string(raw), e)
	}
	if e = tree.SyncFile("state.json"); e != nil {
		t.Fatal(e)
	}
	if e = tree.RemoveFile("state.json"); e != nil {
		t.Fatal(e)
	}
	if _, e = tree.ReadFile("state.json", 100); !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
	root, e := tree.PinnedRoot()
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if root.Name() != dir {
		t.Fatal("wrong pinned directory")
	}
	if e = tree.CreateFile("nonempty.lock", []byte("untrusted")); e != nil {
		t.Fatal(e)
	}
	if other, e := tree.Lock(context.Background(), "nonempty.lock"); e == nil {
		other.Close()
		t.Fatal("nonempty lock accepted")
	}
}

func TestPrivateTreeLockProcessExit(t *testing.T) {
	if path := os.Getenv("NT_PRIVATE_TREE_LOCK_CHILD"); path != "" {
		root, e := os.OpenRoot(path)
		if e != nil {
			t.Fatal(e)
		}
		defer root.Close()
		sid, e := currentSID()
		if e != nil {
			t.Fatal(e)
		}
		tree, e := openTree(root, sid)
		if e != nil {
			t.Fatal(e)
		}
		defer tree.Close()
		lock, e := tree.Lock(context.Background(), "process.lock")
		if e != nil {
			t.Fatal(e)
		}
		defer lock.Close()
		if e = tree.CreateAtomicFile("child-ready", []byte("ready")); e != nil {
			t.Fatal(e)
		}
		for {
			time.Sleep(20 * time.Millisecond)
		}
	}
	tree, path := fixtureTree(t)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestPrivateTreeLockProcessExit$", "-test.timeout=10s")
	cmd.Env = append(os.Environ(), "NT_PRIVATE_TREE_LOCK_CHILD="+path)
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
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, e = tree.ReadFile("child-ready", 100); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not lock", e)
		}
		time.Sleep(20 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	if lock, e := tree.Lock(ctx, "process.lock"); !errors.Is(e, context.DeadlineExceeded) {
		if lock != nil {
			lock.Close()
		}
		cancel()
		t.Fatal("process lock bypassed", e)
	}
	cancel()
	if e = cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	cmd.Wait()
	waited = true
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	lock, e := tree.Lock(ctx, "process.lock")
	if e != nil {
		t.Fatal("process death left stale lock", e)
	}
	lock.Close()
}

func fixtureTree(t *testing.T) (*MachineTree, string) {
	t.Helper()
	path := privateDir(t)
	root, e := os.OpenRoot(path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { root.Close() })
	sid, e := currentSID()
	if e != nil {
		t.Fatal(e)
	}
	tree, e := openTree(root, sid)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { tree.Close() })
	if sid != systemSID {
		if other, e := OpenMachineTree(root); e == nil {
			other.Close()
			t.Fatal("non-System deployment tree accepted")
		}
	}
	return tree, path
}
func TestPrivateTreePublicationAndMetadata(t *testing.T) {
	tree, _ := fixtureTree(t)
	pending, e := tree.CreateDirectory("pending-candidate")
	if e != nil {
		t.Fatal(e)
	}
	data := bytes.Repeat([]byte("payload"), 16384)
	if e = pending.CreateFile("应用.bin", data); e != nil {
		t.Fatal(e)
	}
	if e = pending.CreateFile("应用.bin", []byte("overwrite")); e == nil {
		t.Fatal("candidate overwritten")
	}
	if _, e = pending.ReadFile("应用.bin", 100); e == nil {
		t.Fatal("read limit ignored")
	}
	pending.Close()
	if e = tree.RenameDirectory("pending-candidate", "release-candidate"); e != nil {
		t.Fatal(e)
	}
	final, e := tree.OpenDirectory("release-candidate")
	if e != nil {
		t.Fatal(e)
	}
	raw, e := final.ReadFile("应用.bin", int64(len(data)))
	final.Close()
	if e != nil || !bytes.Equal(raw, data) {
		t.Fatal("publication mismatch", e)
	}
	another, e := tree.CreateDirectory("another")
	if e != nil {
		t.Fatal(e)
	}
	another.Close()
	if e = tree.RenameDirectory("another", "release-candidate"); e == nil {
		t.Fatal("existing release replaced")
	}
	if e = tree.ReplaceFile("journal.json", []byte("first")); e != nil {
		t.Fatal(e)
	}
	if e = tree.ReplaceFile("journal.json", []byte("second")); e != nil {
		t.Fatal(e)
	}
	raw, e = tree.ReadFile("journal.json", 100)
	if e != nil || string(raw) != "second" {
		t.Fatal("metadata replacement", e)
	}
	for i := 0; i < 2; i++ {
		names, e := tree.Names(3)
		if e != nil || len(names) != 3 {
			t.Fatal("bounded enumeration", names, e)
		}
	}
	if _, e = tree.Names(2); e == nil {
		t.Fatal("directory limit ignored")
	}
}
func TestPrivateTreeRefusesAliasesAndUnsafeNames(t *testing.T) {
	for _, kind := range []string{"hardlink", "broad-acl"} {
		t.Run(kind, func(t *testing.T) {
			tree, path := fixtureTree(t)
			if e := tree.CreateFile("payload", []byte("original")); e != nil {
				t.Fatal(e)
			}
			if kind == "hardlink" {
				if e := os.Link(filepath.Join(path, "payload"), filepath.Join(path, "alias")); e != nil {
					t.Fatal(e)
				}
			} else {
				setDACL(t, filepath.Join(path, "payload"), "D:P(A;;FA;;;WD)")
			}
			if _, e := tree.ReadFile("payload", 100); e == nil {
				t.Fatal("unsafe file read")
			}
			if e := tree.ReplaceFile("payload", []byte("changed")); e == nil {
				t.Fatal("unsafe file replaced")
			}
		})
	}
	for _, name := range []string{"", ".", "..", "../escape", `..\escape`, "file:stream", "NUL", "COM1.exe", "trail.", "trail ", "C:\\elsewhere", "a/b"} {
		if treeName(name) {
			t.Fatal("unsafe component", name)
		}
	}
	for _, name := range []string{"app.exe", "中文 文件.json", "stage-01"} {
		if !treeName(name) {
			t.Fatal("valid component rejected", name)
		}
	}
}
