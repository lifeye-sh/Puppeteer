//go:build linux

package projectfiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"syscall"

	"golang.org/x/sys/unix"
	"puppeteer/backend/internal/platform/artifactzip"
)

// A root must be provisioned by trusted runner installation code, not derived
// from an archive or unauthenticated peer. Only the current effective UID may
// access it. os.Root anchors all work even if an ancestor directory is renamed.
func privateRoot(root *os.Root) (*os.File, error) {
	if root == nil {
		return nil, ErrInvalid
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	st, err := dir.Stat()
	if err != nil {
		dir.Close()
		return nil, err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || st.Mode().Perm() != 0700 || st.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 || !ok || owner.Uid != uint32(os.Geteuid()) {
		dir.Close()
		return nil, ErrInvalid
	}
	return dir, nil
}

// Stage verifies the pinned ZIP digest and prepares a new private candidate.
// A repeated attempt is a conflict, never permission to overwrite/re-execute.
// Ordinary errors remove only this call's pending directory. A crash may leave
// it behind; callers must reconcile it, not blindly delete and retry.
func Stage(ctx context.Context, root *os.Root, in Input, data []byte) (receipt Receipt, err error) {
	if !in.valid() || len(data) == 0 || len(data) > artifactzip.MaxBytes {
		return receipt, ErrInvalid
	}
	if err = ctx.Err(); err != nil {
		return receipt, err
	}
	// Own the bytes before validating and extracting; later caller mutations do
	// not change the candidate. Concurrent mutation during this copy is forbidden.
	data = bytes.Clone(data)
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != in.ArtifactSHA256 {
		return receipt, ErrIntegrity
	}
	dir, err := privateRoot(root)
	if err != nil {
		return receipt, err
	}
	defer dir.Close()
	pending, ready := "pending-"+in.AttemptID, "stage-"+in.AttemptID
	if _, e := root.Lstat(ready); e == nil {
		return receipt, ErrConflict
	} else if !errors.Is(e, fs.ErrNotExist) {
		return receipt, e
	}
	if err = root.Mkdir(pending, 0700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			err = ErrConflict
		}
		return receipt, err
	}
	owned := true
	defer func() {
		if owned {
			err = errors.Join(err, root.RemoveAll(pending))
		}
	}()
	stage, err := root.OpenRoot(pending)
	if err != nil {
		return receipt, err
	}
	defer stage.Close()
	if err = stage.Mkdir("payload", 0700); err != nil {
		return receipt, err
	}
	manifest := Manifest{Version: 1, Input: in, Entries: []Entry{}}
	info, err := artifactzip.Walk(ctx, data, func(item artifactzip.Entry, reader io.Reader) error {
		entry := Entry{Path: item.Path, Directory: item.Directory, Size: item.Size, Mode: 0600}
		name := "payload/" + item.Path
		if item.Directory {
			entry.Mode = 0700
			if e := stage.MkdirAll(name, 0700); e != nil {
				return e
			}
		} else {
			if item.Mode.Perm()&0111 != 0 {
				entry.Mode = 0700
			}
			if e := stage.MkdirAll(path.Dir(name), 0700); e != nil {
				return e
			}
			f, e := stage.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fs.FileMode(entry.Mode))
			if e != nil {
				return e
			}
			if e = f.Chmod(fs.FileMode(entry.Mode)); e != nil {
				f.Close()
				return e
			}
			hash := sha256.New()
			n, copyErr := io.Copy(io.MultiWriter(f, hash), reader)
			if copyErr == nil {
				copyErr = f.Sync()
			}
			closeErr := f.Close()
			if e = errors.Join(copyErr, closeErr); e != nil {
				return e
			}
			if n != item.Size {
				return ErrIntegrity
			}
			entry.SHA256 = hex.EncodeToString(hash.Sum(nil))
		}
		manifest.Entries = append(manifest.Entries, entry)
		return nil
	})
	if err != nil {
		return receipt, err
	}
	sort.Slice(manifest.Entries, func(i, j int) bool { return manifest.Entries[i].Path < manifest.Entries[j].Path })
	raw, err := json.Marshal(manifest)
	if err != nil {
		return receipt, err
	}
	if len(raw) > manifestLimit {
		return receipt, ErrInvalid
	}
	f, err := stage.OpenFile("manifest.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return receipt, err
	}
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return receipt, err
	}
	_, writeErr := f.Write(raw)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	err = errors.Join(writeErr, f.Close())
	if err != nil {
		return receipt, err
	}
	// Persist every created directory, children before parents, before promotion.
	var dirs []string
	err = fs.WalkDir(stage.FS(), ".", func(name string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if d.IsDir() {
			dirs = append(dirs, name)
		}
		return nil
	})
	if err != nil {
		return receipt, err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err = ctx.Err(); err != nil {
			return receipt, err
		}
		f, e := stage.Open(dirs[i])
		if e != nil {
			return receipt, e
		}
		st, e := f.Stat()
		if e != nil {
			f.Close()
			return receipt, e
		}
		if !matchesFile(st, Entry{Directory: true, Mode: 0700}) {
			f.Close()
			return receipt, ErrIntegrity
		}
		e = errors.Join(f.Sync(), f.Close())
		if e != nil {
			return receipt, e
		}
	}
	if err = ctx.Err(); err != nil {
		return receipt, err
	}
	// Linux RENAME_NOREPLACE ensures promotion never replaces a raced-in path,
	// even an empty directory or a symlink. No destructive fallback is allowed.
	err = unix.Renameat2(int(dir.Fd()), pending, int(dir.Fd()), ready, unix.RENAME_NOREPLACE)
	if err != nil {
		if errors.Is(err, unix.EEXIST) {
			err = ErrConflict
		}
		return receipt, err
	}
	owned = false
	manifestSum := sha256.Sum256(raw)
	receipt = Receipt{Input: in, ManifestSHA256: hex.EncodeToString(manifestSum[:]), ExpandedSize: info.ExpandedSize, FileCount: info.FileCount, EntryCount: info.EntryCount}
	if err = dir.Sync(); err != nil {
		return receipt, errors.Join(ErrUncertain, err)
	}
	return receipt, nil
}

// Verify compares a candidate to the trusted receipt, including each file's
// digest, permissions, link count and tree membership. It is a point-in-time
// read-only check, not a lock, ownership grant or promise of future immutability.
func Verify(ctx context.Context, root *os.Root, receipt Receipt) (Manifest, error) {
	var manifest Manifest
	if !receipt.valid() {
		return manifest, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return manifest, err
	}
	dir, err := privateRoot(root)
	if err != nil {
		return manifest, err
	}
	defer dir.Close()
	name := receipt.Candidate()
	st, err := root.Lstat(name)
	if err != nil {
		return manifest, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return manifest, ErrIntegrity
	}
	stage, err := root.OpenRoot(name)
	if err != nil {
		return manifest, err
	}
	defer stage.Close()
	guard, err := privateRoot(stage)
	if err != nil {
		return manifest, err
	}
	guard.Close()
	raw, err := readManifest(stage)
	if err != nil {
		return manifest, err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != receipt.ManifestSHA256 {
		return manifest, ErrIntegrity
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || manifest.Version != 1 || manifest.Input != receipt.Input || len(manifest.Entries) != receipt.EntryCount {
		return Manifest{}, ErrIntegrity
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return Manifest{}, ErrIntegrity
	}
	expected := map[string]Entry{".": {Directory: true, Mode: 0700}, "payload": {Directory: true, Mode: 0700}, "manifest.json": {Size: int64(len(raw)), Mode: 0600, SHA256: receipt.ManifestSHA256}}
	var expanded int64
	files := 0
	for i, e := range manifest.Entries {
		if !artifactzip.PortableName(e.Path) || i > 0 && manifest.Entries[i-1].Path >= e.Path || e.Size < 0 || e.Size > artifactzip.MaxExpandedBytes {
			return Manifest{}, ErrIntegrity
		}
		if e.Directory {
			if e.Mode != 0700 || e.Size != 0 || e.SHA256 != "" {
				return Manifest{}, ErrIntegrity
			}
		} else {
			if e.Mode != 0600 && e.Mode != 0700 || !hashPattern.MatchString(e.SHA256) {
				return Manifest{}, ErrIntegrity
			}
			expanded += e.Size
			files++
		}
		name := "payload/" + e.Path
		if old, ok := expected[name]; ok && (!old.Directory || !e.Directory) {
			return Manifest{}, ErrIntegrity
		}
		expected[name] = e
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if old, ok := expected[parent]; ok && !old.Directory {
				return Manifest{}, ErrIntegrity
			}
			expected[parent] = Entry{Directory: true, Mode: 0700}
		}
	}
	if expanded != receipt.ExpandedSize || files != receipt.FileCount {
		return Manifest{}, ErrIntegrity
	}
	err = fs.WalkDir(stage.FS(), ".", func(name string, entry fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		want, ok := expected[name]
		if !ok {
			return ErrIntegrity
		}
		delete(expected, name)
		st, e := entry.Info()
		if e != nil {
			return e
		}
		if !matchesFile(st, want) {
			return ErrIntegrity
		}
		if want.Directory {
			return nil
		}
		f, e := stage.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if e != nil {
			return e
		}
		defer f.Close()
		st, e = f.Stat()
		if e != nil {
			return e
		}
		if !matchesFile(st, want) {
			return ErrIntegrity
		}
		h := sha256.New()
		n, e := io.Copy(h, io.LimitReader(contextReader{ctx, f}, want.Size+1))
		if e != nil {
			return e
		}
		if n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
			return ErrIntegrity
		}
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}
	if len(expected) != 0 {
		return Manifest{}, ErrIntegrity
	}
	return manifest, nil
}

func matchesFile(st fs.FileInfo, want Entry) bool {
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) || st.Mode().Perm() != fs.FileMode(want.Mode) || st.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return false
	}
	if want.Directory {
		return st.IsDir()
	}
	return st.Mode().IsRegular() && st.Size() == want.Size && owner.Nlink == 1
}
func readManifest(root *os.Root) ([]byte, error) {
	f, err := root.OpenFile("manifest.json", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > manifestLimit || !matchesFile(st, Entry{Size: st.Size(), Mode: 0600}) {
		return nil, ErrIntegrity
	}
	raw, err := io.ReadAll(io.LimitReader(f, manifestLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > manifestLimit {
		return nil, ErrIntegrity
	}
	return raw, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(p)
}
