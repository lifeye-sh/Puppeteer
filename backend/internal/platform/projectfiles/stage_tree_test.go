package projectfiles

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This portable filesystem double exercises the candidate algorithm, not the
// Windows ACL/handle contract. winprivate has separate native NTFS tests.
type testCandidateTree struct {
	name      string
	writes    *int
	failAfter int
}

func (t testCandidateTree) Close() error { return nil }
func (t testCandidateTree) OpenDirectory(name string) (candidateTree, error) {
	p := filepath.Join(t.name, name)
	s, e := os.Stat(p)
	if e != nil {
		return nil, e
	}
	if !s.IsDir() {
		return nil, ErrIntegrity
	}
	t.name = p
	return t, nil
}
func (t testCandidateTree) CreateDirectory(name string) (candidateTree, error) {
	p := filepath.Join(t.name, name)
	if e := os.Mkdir(p, 0700); e != nil {
		return nil, e
	}
	t.name = p
	return t, nil
}
func (t testCandidateTree) CreateFile(name string, raw []byte) error {
	if t.writes != nil {
		*t.writes++
		if t.failAfter > 0 && *t.writes >= t.failAfter {
			return errors.New("injected disk failure")
		}
	}
	f, e := os.OpenFile(filepath.Join(t.name, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(raw)
	return errors.Join(e, f.Close())
}
func (t testCandidateTree) ReadFile(name string, limit int64) ([]byte, error) {
	p := filepath.Join(t.name, name)
	s, e := os.Lstat(p)
	if e != nil {
		return nil, e
	}
	if !s.Mode().IsRegular() || s.Size() > limit {
		return nil, ErrIntegrity
	}
	return os.ReadFile(p)
}
func (t testCandidateTree) Names(limit int) ([]string, error) {
	es, e := os.ReadDir(t.name)
	if e != nil {
		return nil, e
	}
	if len(es) > limit {
		return nil, ErrIntegrity
	}
	out := []string{}
	for _, item := range es {
		out = append(out, item.Name())
	}
	return out, nil
}
func (t testCandidateTree) RenameDirectory(from, to string) error {
	if _, e := os.Lstat(filepath.Join(t.name, to)); e == nil {
		return fs.ErrExist
	} else if !errors.Is(e, fs.ErrNotExist) {
		return e
	}
	return os.Rename(filepath.Join(t.name, from), filepath.Join(t.name, to))
}
func treeArchive(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range names {
		h := &zip.FileHeader{Name: name, Method: zip.Store}
		h.SetMode(0700)
		if strings.HasSuffix(name, "/") {
			h.SetMode(fs.ModeDir | 0700)
		}
		w, e := z.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		if !strings.HasSuffix(name, "/") {
			if _, e = w.Write([]byte("application payload\n")); e != nil {
				t.Fatal(e)
			}
		}
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func treeInput(data []byte) Input {
	return Input{AttemptID: "3de781dd-54c8-4053-9c39-9eeb05170b40", ArtifactSHA256: treeHash(data)}
}
func TestCandidateTreeRoundTripAndTampering(t *testing.T) {
	for _, change := range []string{"none", "payload", "extra", "missing", "manifest", "wrong-count", "wrong-digest"} {
		t.Run(change, func(t *testing.T) {
			root := testCandidateTree{name: t.TempDir()}
			data := treeArchive(t, "目录/app.exe", "empty/", "目录/")
			in := treeInput(data)
			r, e := stageTree(context.Background(), root, in, data)
			if e != nil {
				t.Fatal(e)
			}
			if r.FileCount != 1 || r.EntryCount != 3 {
				t.Fatal(r)
			}
			m, e := verifyTree(context.Background(), root, r)
			if e != nil || len(m.Entries) != 3 {
				t.Fatal(m, e)
			}
			if _, e = stageTree(context.Background(), root, in, data); !errors.Is(e, ErrConflict) {
				t.Fatal("duplicate", e)
			}
			p := filepath.Join(root.name, r.Candidate())
			e = nil
			switch change {
			case "payload":
				e = os.WriteFile(filepath.Join(p, "payload", "目录", "app.exe"), []byte("tamper"), 0600)
			case "extra":
				e = os.WriteFile(filepath.Join(p, "payload", "extra"), nil, 0600)
			case "missing":
				e = os.Remove(filepath.Join(p, "payload", "目录", "app.exe"))
			case "manifest":
				e = os.WriteFile(filepath.Join(p, "manifest.json"), []byte("{}"), 0600)
			case "wrong-count":
				r.EntryCount++
			case "wrong-digest":
				r.ManifestSHA256 = strings.Repeat("f", 64)
			}
			if e != nil {
				t.Fatal(e)
			}
			_, e = verifyTree(context.Background(), root, r)
			if change == "none" && e != nil || change != "none" && e == nil {
				t.Fatal("verification", change, e)
			}
		})
	}
}
func TestCandidateTreeInvalidArchiveHasNoWrites(t *testing.T) {
	for _, names := range [][]string{{"app", "../escape"}, {"app", "APP"}, {"a/b", "a"}, {"app:secret"}, {"NUL.exe"}} {
		t.Run(strings.Join(names, "-"), func(t *testing.T) {
			root := testCandidateTree{name: t.TempDir()}
			data := treeArchive(t, names...)
			if _, e := stageTree(context.Background(), root, treeInput(data), data); e == nil {
				t.Fatal("invalid archive accepted")
			}
			names, e := root.Names(1)
			if e != nil || len(names) != 0 {
				t.Fatal("invalid archive mutated tree", names, e)
			}
		})
	}
}
func TestCandidateTreeInterruptedAttemptCannotBeReused(t *testing.T) {
	count := 0
	root := testCandidateTree{name: t.TempDir(), writes: &count, failAfter: 2}
	data := treeArchive(t, "a", "b")
	in := treeInput(data)
	if _, e := stageTree(context.Background(), root, in, data); e == nil {
		t.Fatal("disk failure ignored")
	}
	if _, e := root.OpenDirectory("pending-" + in.AttemptID); e != nil {
		t.Fatal("missing interrupted evidence", e)
	}
	if _, e := root.OpenDirectory("stage-" + in.AttemptID); !errors.Is(e, fs.ErrNotExist) {
		t.Fatal("partial promoted", e)
	}
	root.failAfter = 0
	if _, e := stageTree(context.Background(), root, in, data); !errors.Is(e, ErrConflict) {
		t.Fatal("interrupted attempt reused", e)
	}
	in.AttemptID = "7a348007-b75b-4c77-a68f-eec60dd0eaae"
	r, e := stageTree(context.Background(), root, in, data)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = verifyTree(context.Background(), root, r); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = verifyTree(ctx, root, r); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
