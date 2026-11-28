//go:build linux

package projecttaskoutput

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func workingRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func put(t *testing.T, root *os.Root, path string, data []byte) {
	t.Helper()
	if err := root.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCollectFreshFilesFromExistingWorkspace(t *testing.T) {
	root := workingRoot(t)
	for _, p := range []string{"same", "updated", "replaced", "deleted"} {
		put(t, root, p, []byte("original"))
	}
	names := []string{"same", "updated", "replaced", "deleted", "reports/empty", "absent"}
	b, err := Prepare(root, names)
	if err != nil {
		t.Fatal(err)
	}
	names[0] = "ignored" // the caller can reuse its request after preparation
	if err := root.Chmod("same", 0400); err != nil {
		t.Fatal(err)
	}
	put(t, root, "updated", []byte("new text"))
	put(t, root, "replacement", []byte("original"))
	if err := root.Rename("replacement", "replaced"); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove("deleted"); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir("reports", 0700); err != nil {
		t.Fatal(err)
	}
	put(t, root, "reports/empty", nil)
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	files, missing, stale, err := b.Collect(t.Context(), z, root)
	if err != nil || !slices.Equal(missing, []string{"deleted", "absent"}) || !slices.Equal(stale, []string{"same"}) {
		t.Fatalf("missing %v, stale %v, error %v", missing, stale, err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(data.Bytes()), int64(data.Len()))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"updated": "new text", "replaced": "original", "reports/empty": ""}
	if len(files) != len(want) || len(r.File) != len(want) {
		t.Fatalf("archive count %d, metadata count %d", len(r.File), len(files))
	}
	for i, f := range r.File {
		v := files[i]
		content, exists := want[v.Path]
		if !exists || f.Name != "results/"+v.Path || v.Size != int64(len(content)) || v.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(content))) {
			t.Fatal(f.Name, v)
		}
		member, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		actual, err := io.ReadAll(member)
		member.Close()
		if err != nil || string(actual) != content {
			t.Fatalf("member %s: %q, %v", v.Path, actual, err)
		}
		delete(want, v.Path)
	}
}

func TestRejectUnsafeResultsBeforeAndAfterRun(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		setup      func(*os.Root) error
	}{
		{"leaf symlink", "output", func(r *os.Root) error { return r.Symlink("absent", "output") }},
		{"directory symlink", "alias/output", func(r *os.Root) error { return r.Symlink(t.TempDir(), "alias") }},
		{"hard link", "output", func(r *os.Root) error { put(t, r, "original", nil); return r.Link("original", "output") }},
		{"fifo", "output", func(r *os.Root) error { return unix.Mkfifo(r.Name()+"/output", 0600) }},
		{"directory member", "output", func(r *os.Root) error { return r.Mkdir("output", 0700) }},
		{"file parent", "output/child", func(r *os.Root) error { return r.WriteFile("output", nil, 0600) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := workingRoot(t)
			names := []string{tc.path}
			b, err := Prepare(root, names)
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.setup(root); err != nil {
				t.Fatal(err)
			}
			if _, err := Prepare(root, names); err == nil {
				t.Fatal("unsafe result accepted before execution")
			}
			if _, _, _, err := b.Collect(t.Context(), zip.NewWriter(io.Discard), root); err == nil {
				t.Fatal("unsafe result accepted after execution")
			}
		})
	}
}

func TestCollectFileLimits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sizes   []int
		wantErr bool
	}{
		{"file limit", []int{MaxFileBytes + 1}, true},
		{"total limit", []int{MaxFileBytes, MaxFileBytes, MaxFileBytes, MaxFileBytes, 1}, true},
		{"exact limits", []int{MaxFileBytes, MaxFileBytes, MaxFileBytes, MaxFileBytes}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := workingRoot(t)
			var names []string
			for i := range tc.sizes {
				names = append(names, fmt.Sprintf("report-%d", i))
			}
			b, err := Prepare(root, names)
			if err != nil {
				t.Fatal(err)
			}
			for i, size := range tc.sizes {
				put(t, root, names[i], make([]byte, size))
			}
			if _, err := Prepare(root, names); (err != nil) != tc.wantErr {
				t.Fatalf("unexpected baseline error %v", err)
			}
			z := zip.NewWriter(io.Discard)
			_, _, _, err = b.Collect(t.Context(), z, root)
			if (err != nil) != tc.wantErr {
				t.Fatalf("unexpected collection error %v", err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPrepareRejectsDevicesAndMountCrossings(t *testing.T) {
	dev, err := os.OpenRoot("/dev")
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if _, err := Prepare(dev, []string{"null"}); err == nil {
		t.Fatal("accepted a character device")
	}
	root, err := os.OpenRoot("/")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := Prepare(root, []string{"proc/version"}); !errors.Is(err, unix.EXDEV) {
		t.Fatalf("expected mount crossing to fail, got %v", err)
	}
}

func TestContractNamesAndRoot(t *testing.T) {
	for _, names := range [][]string{
		{"../outside"}, {"/abs"}, {"r/CON"}, {"a", "a/b"}, {"A", "a"}, {"Dir/a", "dir/b"}, {"k/a", "K/b"}, make([]string, MaxFiles+1),
	} {
		if ValidNames(names) {
			t.Fatal("accepted invalid contract", names)
		}
	}
	if !ValidNames([]string{"a/c", "a/d"}) {
		t.Fatal("shared directory rejected")
	}
	root := workingRoot(t)
	b, err := Prepare(root, []string{"absent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = b.Collect(t.Context(), zip.NewWriter(io.Discard), workingRoot(t)); err == nil {
		t.Fatal("accepted substituted working directory")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, _, err = b.Collect(ctx, zip.NewWriter(io.Discard), root); !errors.Is(err, context.Canceled) {
		t.Fatal("did not cancel collection", err)
	}
}

type updatingWriter struct {
	mutate func()
}

func (w *updatingWriter) Write(p []byte) (int, error) {
	if w.mutate != nil {
		w.mutate()
		w.mutate = nil
	}
	return len(p), nil
}

func TestPathReplacementDuringArchive(t *testing.T) {
	root := workingRoot(t)
	b, err := Prepare(root, []string{"report"})
	if err != nil {
		t.Fatal(err)
	}
	put(t, root, "report", []byte(strings.Repeat("r", 1<<16)))
	put(t, root, "new", []byte(strings.Repeat("n", 1<<16)))
	z := zip.NewWriter(&updatingWriter{func() {
		if err := root.Rename("new", "report"); err != nil {
			t.Fatal(err)
		}
	}})
	if _, _, _, err := b.Collect(t.Context(), z, root); err == nil {
		t.Fatal("name replacement went undetected")
	}
}
