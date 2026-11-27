//go:build linux

package projectpublish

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
	"sort"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"puppeteer/backend/internal/platform/projectfiles"
)

func noACL(f *os.File) error {
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, err := unix.Fgetxattr(int(f.Fd()), name, nil)
		if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
			continue
		}
		if err != nil {
			return err
		}
		return ErrInvalid
	}
	return nil
}
func matches(st fs.FileInfo, mode fs.FileMode, gid uint32, dir bool) bool {
	u, ok := st.Sys().(*syscall.Stat_t)
	if !ok || u.Uid != 0 || u.Gid != gid || st.Mode().Perm() != mode || st.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return false
	}
	return dir && st.IsDir() || !dir && st.Mode().IsRegular() && u.Nlink == 1
}
func openDir(root *os.Root, name string, mode fs.FileMode, gid uint32) (*os.File, error) {
	if root == nil {
		return nil, ErrInvalid
	}
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && !matches(st, mode, gid, true) {
		err = ErrInvalid
	}
	if err == nil {
		err = noACL(f)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
func lock(ctx context.Context, f *os.File) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, unix.EINTR) && !errors.Is(err, unix.EAGAIN) {
			return err
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
func syncClose(f *os.File) error { return errors.Join(f.Sync(), f.Close()) }
func checkCaller(ctx context.Context, b Binding) error {
	if !b.valid() {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return ErrDenied
	}
	return nil
}
func createDir(root *os.Root, name string) (err error) {
	if err = root.Mkdir(name, 0700); err != nil {
		return err
	}
	// Only remove this newly created, still-empty directory if setup fails.
	defer func() {
		if err != nil {
			err = errors.Join(err, root.Remove(name))
		}
	}()
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = f.Chown(0, 0); err != nil {
		return err
	}
	if err = f.Chmod(0700); err != nil {
		return err
	}
	return noACL(f)
}
func writeMetadata(root *os.Root, name string, data []byte) error {
	if len(data) > metadataLimit {
		return ErrInvalid
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err = f.Chown(0, 0); err == nil {
		err = f.Chmod(0600)
	}
	if err == nil {
		err = noACL(f)
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if err != nil {
		f.Close()
		return err
	}
	return syncClose(f)
}
func readMetadata(root *os.Root, name string, out any) ([]byte, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !matches(st, 0600, 0, false) || st.Size() < 1 || st.Size() > metadataLimit {
		return nil, ErrIntegrity
	}
	if err = noACL(f); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, metadataLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > metadataLimit || json.Unmarshal(raw, out) != nil {
		return nil, ErrIntegrity
	}
	canonical, err := json.Marshal(out)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, ErrIntegrity
	}
	return raw, nil
}
func bindingRoot(root *os.Root, b Binding) (*os.File, error) {
	dir, err := openDir(root, ".", 0750, b.GID)
	if err != nil {
		return nil, err
	}
	var got Binding
	if _, err = readMetadata(root, bindingFile, &got); err == nil && got != b {
		err = ErrConflict
	}
	if err == nil {
		var f *os.File
		f, err = openDir(root, pendingDirectory, 0700, 0)
		if err == nil {
			f.Close()
		}
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

// Provision creates only a dedicated per-unit child of a trusted 0755 root/root
// parent. Existing directories are never adopted without an exact binding.
func Provision(ctx context.Context, parent *os.Root, b Binding) (out *os.Root, err error) {
	if err = checkCaller(ctx, b); err != nil {
		return nil, err
	}
	dir, err := openDir(parent, ".", 0755, 0)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if err = lock(ctx, dir); err != nil {
		return nil, err
	}
	name := b.Directory()
	if st, e := parent.Lstat(name); e == nil {
		if !matches(st, 0750, b.GID, true) {
			return nil, ErrConflict
		}
		out, err = parent.OpenRoot(name)
		if err != nil {
			return nil, err
		}
		guard, e := bindingRoot(out, b)
		if e != nil {
			out.Close()
			return nil, e
		}
		e = syncClose(guard)
		if e == nil {
			e = dir.Sync()
		}
		if e != nil {
			out.Close()
			return nil, errors.Join(ErrUncertain, e)
		}
		return out, nil
	} else if !errors.Is(e, fs.ErrNotExist) {
		return nil, e
	}
	pending := ".initializing-" + b.Owner.UnitID
	if err = createDir(parent, pending); err != nil {
		if errors.Is(err, fs.ErrExist) {
			err = ErrConflict
		}
		return nil, err
	}
	owned := true
	defer func() {
		if owned {
			err = errors.Join(err, parent.RemoveAll(pending))
		}
	}()
	unit, err := parent.OpenRoot(pending)
	if err != nil {
		return nil, err
	}
	defer unit.Close()
	raw, _ := json.Marshal(b)
	if err = writeMetadata(unit, bindingFile, raw); err != nil {
		return nil, err
	}
	if err = createDir(unit, pendingDirectory); err != nil {
		return nil, err
	}
	priv, err := openDir(unit, pendingDirectory, 0700, 0)
	if err != nil {
		return nil, err
	}
	if err = syncClose(priv); err != nil {
		return nil, err
	}
	f, err := unit.Open(".")
	if err != nil {
		return nil, err
	}
	if err = f.Chown(0, int(b.GID)); err == nil {
		err = f.Chmod(0750)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	if err = syncClose(f); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = unix.Renameat2(int(dir.Fd()), pending, int(dir.Fd()), name, unix.RENAME_NOREPLACE); err != nil {
		return nil, err
	}
	owned = false
	if err = dir.Sync(); err != nil {
		return nil, errors.Join(ErrUncertain, err)
	}
	return parent.OpenRoot(name)
}

func Publish(ctx context.Context, source, destination *os.Root, b Binding, receipt projectfiles.Receipt) (Receipt, error) {
	return publish(ctx, source, destination, b, receipt, nil)
}

// checkpoint exists only for cancellation/interruption tests, never wire input.
func publish(ctx context.Context, source, destination *os.Root, b Binding, receipt projectfiles.Receipt, checkpoint func(string) error) (out Receipt, err error) {
	if err = checkCaller(ctx, b); err != nil {
		return out, err
	}
	if !validSource(receipt) {
		return out, ErrInvalid
	}
	dir, err := bindingRoot(destination, b)
	if err != nil {
		return out, err
	}
	defer dir.Close()
	if err = lock(ctx, dir); err != nil {
		return out, err
	}
	if _, err = destination.Lstat("release-" + receipt.AttemptID); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = ErrConflict
		}
		return out, err
	}
	files, err := projectfiles.Verify(ctx, source, receipt)
	if err != nil {
		return out, err
	}
	tree, err := expected(files, receipt)
	if err != nil {
		return out, err
	}
	priv, err := destination.OpenRoot(pendingDirectory)
	if err != nil {
		return out, err
	}
	defer priv.Close()
	privFD, err := openDir(priv, ".", 0700, 0)
	if err != nil {
		return out, err
	}
	defer privFD.Close()
	if err = createDir(priv, receipt.AttemptID); err != nil {
		if errors.Is(err, fs.ErrExist) {
			err = ErrConflict
		}
		return out, err
	}
	owned := true
	defer func() {
		if owned {
			err = errors.Join(err, priv.RemoveAll(receipt.AttemptID))
		}
	}()
	copyRoot, err := priv.OpenRoot(receipt.AttemptID)
	if err != nil {
		return out, err
	}
	defer copyRoot.Close()
	sourceRoot, err := source.OpenRoot(receipt.Candidate())
	if err != nil {
		return out, err
	}
	defer sourceRoot.Close()
	paths := make([]string, 0, len(tree))
	for name := range tree {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	for _, name := range paths {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		want := tree[name]
		if want.Directory {
			if err = createDir(copyRoot, name); err != nil {
				return out, err
			}
			continue
		}
		if err = copyFile(ctx, sourceRoot, copyRoot, name, want, b.GID); err != nil {
			return out, err
		}
	}
	if _, err = projectfiles.Verify(ctx, source, receipt); err != nil {
		return out, err
	}
	m := manifest{Version: 1, Binding: b, Source: receipt, Files: files}
	raw, err := json.Marshal(m)
	if err != nil {
		return out, err
	}
	if err = writeMetadata(copyRoot, manifestFile, raw); err != nil {
		return out, err
	}
	out = Receipt{Binding: b, Source: receipt, ManifestSHA256: digest(raw)}
	for i := len(paths) - 1; i >= 0; i-- {
		if tree[paths[i]].Directory {
			if err = sealDirectory(copyRoot, paths[i], b.GID); err != nil {
				return out, err
			}
		}
	}
	if err = sealDirectory(copyRoot, ".", b.GID); err != nil {
		return out, err
	}
	if err = verifyVersion(ctx, copyRoot, out, false); err != nil {
		return out, err
	}
	if checkpoint != nil {
		if err = checkpoint("sealed"); err != nil {
			return out, err
		}
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	if err = unix.Renameat2(int(privFD.Fd()), receipt.AttemptID, int(dir.Fd()), out.Directory(), unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			err = ErrConflict
		}
		return out, err
	}
	owned = false
	if checkpoint != nil {
		if err = checkpoint("renamed"); err != nil {
			return out, errors.Join(ErrUncertain, err)
		}
	}
	if err = errors.Join(privFD.Sync(), dir.Sync()); err != nil {
		return out, errors.Join(ErrUncertain, err)
	}
	return out, nil
}
func sealDirectory(root *os.Root, name string, gid uint32) error {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	if err = noACL(f); err == nil {
		err = f.Chown(0, int(gid))
	}
	if err == nil {
		err = f.Chmod(0550)
	}
	if err != nil {
		f.Close()
		return err
	}
	return syncClose(f)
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
func copyFile(ctx context.Context, source, dest *os.Root, name string, want projectfiles.Entry, gid uint32) error {
	in, err := source.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	u, ok := st.Sys().(*syscall.Stat_t)
	sourceMode := fs.FileMode(0600)
	if want.Mode == 0550 {
		sourceMode = 0700
	}
	if !ok || u.Uid != 0 || u.Nlink != 1 || !st.Mode().IsRegular() || st.Mode().Perm() != sourceMode || st.Size() != want.Size {
		return ErrIntegrity
	}
	out, err := dest.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	if err = noACL(out); err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(contextReader{ctx, in}, want.Size+1))
	if err != nil {
		return err
	}
	if n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return ErrIntegrity
	}
	if err = out.Chown(0, int(gid)); err != nil {
		return err
	}
	if err = out.Chmod(fs.FileMode(want.Mode)); err != nil {
		return err
	}
	return out.Sync()
}

func Verify(ctx context.Context, root *os.Root, r Receipt) error { return inspect(ctx, root, r, false) }

// Confirm verifies a retained publication and synchronizes both rename parents;
// it never creates a missing version, resumes a partial copy, or selects it.
func Confirm(ctx context.Context, root *os.Root, r Receipt) error { return inspect(ctx, root, r, true) }
func inspect(ctx context.Context, root *os.Root, r Receipt, confirm bool) error {
	if !r.valid() {
		return ErrInvalid
	}
	if err := checkCaller(ctx, r.Binding); err != nil {
		return err
	}
	dir, err := bindingRoot(root, r.Binding)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = lock(ctx, dir); err != nil {
		return err
	}
	if _, err = root.Lstat(pendingDirectory + "/" + r.Source.AttemptID); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = ErrConflict
		}
		return err
	}
	st, err := root.Lstat(r.Directory())
	if err != nil {
		return err
	}
	if !matches(st, 0550, r.Binding.GID, true) {
		return ErrIntegrity
	}
	version, err := root.OpenRoot(r.Directory())
	if err != nil {
		return err
	}
	defer version.Close()
	if err = verifyVersion(ctx, version, r, confirm); err != nil {
		return err
	}
	if confirm {
		f, err := openDir(root, pendingDirectory, 0700, 0)
		if err != nil {
			return err
		}
		if err = errors.Join(syncClose(f), dir.Sync()); err != nil {
			return errors.Join(ErrUncertain, err)
		}
	}
	return nil
}
func verifyVersion(ctx context.Context, root *os.Root, r Receipt, sync bool) error {
	var m manifest
	raw, err := readMetadata(root, manifestFile, &m)
	if err != nil {
		return err
	}
	if digest(raw) != r.ManifestSHA256 || m.Version != 1 || m.Binding != r.Binding || m.Source != r.Source {
		return ErrIntegrity
	}
	tree, err := expected(m.Files, r.Source)
	if err != nil {
		return err
	}
	tree["."] = projectfiles.Entry{Directory: true, Mode: 0550}
	tree[manifestFile] = projectfiles.Entry{Mode: 0600, Size: int64(len(raw)), SHA256: r.ManifestSHA256}
	var directories []string
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		want, ok := tree[name]
		if !ok {
			return ErrIntegrity
		}
		delete(tree, name)
		st, e := d.Info()
		if e != nil {
			return e
		}
		gid := r.Binding.GID
		if name == manifestFile {
			gid = 0
		}
		if !matches(st, fs.FileMode(want.Mode), gid, want.Directory) {
			return ErrIntegrity
		}
		flags := os.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK
		if want.Directory {
			flags |= unix.O_DIRECTORY
		}
		f, e := root.OpenFile(name, flags, 0)
		if e != nil {
			return e
		}
		defer f.Close()
		st, e = f.Stat()
		if e != nil {
			return e
		}
		if !matches(st, fs.FileMode(want.Mode), gid, want.Directory) {
			return ErrIntegrity
		}
		if e = noACL(f); e != nil {
			return e
		}
		if want.Directory {
			directories = append(directories, name)
			return nil
		}
		h := sha256.New()
		n, e := io.Copy(h, io.LimitReader(contextReader{ctx, f}, want.Size+1))
		if e != nil {
			return e
		}
		if n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
			return ErrIntegrity
		}
		if sync {
			if e = f.Sync(); e != nil {
				return errors.Join(ErrUncertain, e)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(tree) != 0 {
		return ErrIntegrity
	}
	if sync {
		for i := len(directories) - 1; i >= 0; i-- {
			f, e := openDir(root, directories[i], 0550, r.Binding.GID)
			if e != nil {
				return e
			}
			if e = syncClose(f); e != nil {
				return errors.Join(ErrUncertain, e)
			}
		}
	}
	return nil
}
