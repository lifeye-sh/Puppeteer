//go:build linux

package projectfiles

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const attempt = "12345678-1234-1234-1234-123456789abc"

func zipFiles(t *testing.T, names []string, mode fs.FileMode, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range names {
		h := &zip.FileHeader{Name: name, Method: zip.Store}
		h.SetMode(mode)
		f, e := w.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		if !strings.HasSuffix(name, "/") {
			if _, e = f.Write([]byte(content)); e != nil {
				t.Fatal(e)
			}
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}
func inputFor(data []byte) Input {
	sum := sha256.Sum256(data)
	return Input{AttemptID: attempt, ArtifactSHA256: hex.EncodeToString(sum[:])}
}
func stagingRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	name := t.TempDir()
	if e := os.Chmod(name, 0700); e != nil {
		t.Fatal(e)
	}
	r, e := os.OpenRoot(name)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r, name
}
func TestStageAndVerifyRealFiles(t *testing.T) {
	r, _ := stagingRoot(t)
	data := zipFiles(t, []string{"应用目录/app", "empty/", "应用目录/"}, 0777|fs.ModeSetuid, "version-one\n")
	receipt, err := Stage(context.Background(), r, inputFor(data), data)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.FileCount != 1 || receipt.EntryCount != 3 || receipt.ExpandedSize != 12 {
		t.Fatal(receipt)
	}
	manifest, err := Verify(context.Background(), r, receipt)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Entries) != 3 {
		t.Fatal(manifest)
	}
	content, err := r.ReadFile(receipt.Candidate() + "/payload/应用目录/app")
	if err != nil || string(content) != "version-one\n" {
		t.Fatal(string(content), err)
	}
	st, err := r.Stat(receipt.Candidate() + "/payload/应用目录/app")
	if err != nil || st.Mode() != 0700 {
		t.Fatal(st, err)
	}
	if _, err = r.Stat("pending-" + attempt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("pending directory retained", err)
	}
	if _, err = Stage(context.Background(), r, inputFor(data), data); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate attempt not rejected", err)
	}
	if _, err = Verify(context.Background(), r, receipt); err != nil {
		t.Fatal("repeat changed candidate", err)
	}
}
func TestStageRejectsAndCleansOnlyOwnFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		data func(*testing.T) []byte
	}{
		{"traversal", func(t *testing.T) []byte { return zipFiles(t, []string{"../escape"}, 0600, "x") }},
		{"symlink", func(t *testing.T) []byte { return zipFiles(t, []string{"link"}, fs.ModeSymlink|0777, "/outside") }},
		{"case-collision", func(t *testing.T) []byte { return zipFiles(t, []string{"App/a", "app/b"}, 0600, "x") }},
		{"late-crc", func(t *testing.T) []byte {
			data := zipFiles(t, []string{"first", "second"}, 0600, "contents")
			at := bytes.LastIndex(data, []byte("contents"))
			data[at] ^= 1
			return data
		}},
		{"directory-only", func(t *testing.T) []byte { return zipFiles(t, []string{"empty/"}, 0700, "") }},
		{"filesystem-name-limit", func(t *testing.T) []byte { return zipFiles(t, []string{"first", strings.Repeat("x", 300)}, 0600, "x") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, name := stagingRoot(t)
			if e := r.WriteFile("existing", []byte("keep"), 0600); e != nil {
				t.Fatal(e)
			}
			data := tc.data(t)
			if _, e := Stage(context.Background(), r, inputFor(data), data); e == nil {
				t.Fatal("invalid archive accepted")
			}
			entries, e := os.ReadDir(name)
			if e != nil || len(entries) != 1 || entries[0].Name() != "existing" {
				t.Fatal("failed candidate or wrong cleanup", entries, e)
			}
			if b, e := r.ReadFile("existing"); e != nil || string(b) != "keep" {
				t.Fatal("existing file changed")
			}
		})
	}
}
func TestStageDigestCancellationAndRootPolicy(t *testing.T) {
	r, name := stagingRoot(t)
	data := zipFiles(t, []string{"app"}, 0600, strings.Repeat("x", 1<<20))
	in := inputFor(data)
	wrong := in
	wrong.ArtifactSHA256 = strings.Repeat("0", 64)
	if _, e := Stage(context.Background(), r, wrong, data); !errors.Is(e, ErrIntegrity) {
		t.Fatal(e)
	}
	bad := in
	bad.AttemptID = "../escape"
	if _, e := Stage(context.Background(), r, bad, data); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := Stage(ctx, r, in, data); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	during := &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 7}
	if _, e := Stage(during, r, in, data); !errors.Is(e, context.Canceled) {
		t.Fatal("in-progress cancellation ignored", e)
	}
	entries, _ := os.ReadDir(name)
	if len(entries) != 0 {
		t.Fatal("cancelled candidate remains", entries)
	}
	if e := os.Chmod(name, 0755); e != nil {
		t.Fatal(e)
	}
	if _, e := Stage(context.Background(), r, in, data); !errors.Is(e, ErrInvalid) {
		t.Fatal("shared root accepted", e)
	}
}

type cancelAfterChecks struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelAfterChecks) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestStageConcurrentAttemptsAndPendingReservation(t *testing.T) {
	r, _ := stagingRoot(t)
	data := zipFiles(t, []string{"app"}, 0600, "v1")
	in := inputFor(data)
	if e := r.Mkdir("pending-"+attempt, 0700); e != nil {
		t.Fatal(e)
	}
	if e := r.WriteFile("pending-"+attempt+"/sentinel", []byte("old attempt"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := Stage(context.Background(), r, in, data); !errors.Is(e, ErrConflict) {
		t.Fatal("pending attempt overwritten", e)
	}
	if b, e := r.ReadFile("pending-" + attempt + "/sentinel"); e != nil || string(b) != "old attempt" {
		t.Fatal("pending attempt lost")
	}
	// Test fixture explicitly removes its own old reservation before racing.
	if e := r.RemoveAll("pending-" + attempt); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, e := Stage(context.Background(), r, in, data); results <- e }()
	}
	wg.Wait()
	close(results)
	success := 0
	for e := range results {
		if e == nil {
			success++
		} else if !errors.Is(e, ErrConflict) {
			t.Fatal(e)
		}
	}
	if success != 1 {
		t.Fatal("multiple promotions", success)
	}
}
func TestStagePinsRootAcrossAncestorRename(t *testing.T) {
	base := t.TempDir()
	original := filepath.Join(base, "root")
	moved := filepath.Join(base, "moved")
	if e := os.Mkdir(original, 0700); e != nil {
		t.Fatal(e)
	}
	r, e := os.OpenRoot(original)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if e = os.Rename(original, moved); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(original, 0700); e != nil {
		t.Fatal(e)
	}
	data := zipFiles(t, []string{"app"}, 0600, "v1")
	receipt, e := Stage(context.Background(), r, inputFor(data), data)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = Verify(context.Background(), r, receipt); e != nil {
		t.Fatal(e)
	}
	entries, e := os.ReadDir(original)
	if e != nil || len(entries) != 0 {
		t.Fatal("writes redirected to replacement", entries, e)
	}
	if _, e = os.Stat(filepath.Join(moved, receipt.Candidate(), "payload", "app")); e != nil {
		t.Fatal(e)
	}
}
func TestVerifyRejectsTampering(t *testing.T) {
	for _, kind := range []string{"content", "missing", "extra", "permissions", "manifest", "symlink", "hardlink", "directory-link"} {
		t.Run(kind, func(t *testing.T) {
			r, base := stagingRoot(t)
			data := zipFiles(t, []string{"app"}, 0600, "v1")
			receipt, e := Stage(context.Background(), r, inputFor(data), data)
			if e != nil {
				t.Fatal(e)
			}
			candidate := filepath.Join(base, receipt.Candidate())
			file := filepath.Join(candidate, "payload", "app")
			outside := filepath.Join(t.TempDir(), "outside")
			if e = os.WriteFile(outside, []byte("v1"), 0600); e != nil {
				t.Fatal(e)
			}
			switch kind {
			case "content":
				e = os.WriteFile(file, []byte("v2"), 0600)
			case "missing":
				e = os.Remove(file)
			case "extra":
				e = os.WriteFile(filepath.Join(candidate, "payload", "extra"), []byte("x"), 0600)
			case "permissions":
				e = os.Chmod(file, 0644)
			case "manifest":
				e = os.WriteFile(filepath.Join(candidate, "manifest.json"), []byte("{}"), 0600)
			case "symlink", "hardlink":
				if e = os.Remove(file); e != nil {
					t.Fatal(e)
				}
				if kind == "symlink" {
					e = os.Symlink(outside, file)
				} else {
					e = os.Link(outside, file)
				}
			case "directory-link":
				if e = os.Rename(filepath.Join(candidate, "payload"), filepath.Join(candidate, "old")); e != nil {
					t.Fatal(e)
				}
				e = os.Symlink(filepath.Dir(outside), filepath.Join(candidate, "payload"))
			}
			if e != nil {
				t.Fatal(e)
			}
			if _, e = Verify(context.Background(), r, receipt); e == nil {
				t.Fatal("tampering accepted", kind)
			}
			if b, e := os.ReadFile(outside); e != nil || string(b) != "v1" {
				t.Fatal("outside target touched")
			}
		})
	}
}
