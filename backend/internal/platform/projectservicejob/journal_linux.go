//go:build linux

package projectservicejob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"syscall"
	"time"
)

const journalName = "service-execution.json"

func private(f *os.File, dir bool) error {
	st, e := f.Stat()
	if e != nil {
		return e
	}
	native, ok := st.Sys().(*syscall.Stat_t)
	if !ok || native.Uid != uint32(os.Geteuid()) {
		return ErrInvalid
	}
	if dir {
		if st.Mode() != os.ModeDir|0700 {
			return ErrInvalid
		}
	} else if st.Mode() != 0600 || native.Nlink != 1 || st.Size() < 1 || st.Size() > maxJournalBytes {
		return ErrInvalid
	}
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, e = unix.Fgetxattr(int(f.Fd()), name, nil)
		if !errors.Is(e, unix.ENODATA) && !errors.Is(e, unix.ENOTSUP) {
			return ErrInvalid
		}
	}
	return nil
}
func lock(ctx context.Context, root *os.Root) (*os.File, error) {
	if root == nil {
		return nil, ErrInvalid
	}
	f, e := root.Open(".")
	if e != nil {
		return nil, e
	}
	if e = private(f, true); e != nil {
		f.Close()
		return nil, e
	}
	for {
		if e = ctx.Err(); e != nil {
			f.Close()
			return nil, e
		}
		e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if e == nil {
			return f, nil
		}
		if !errors.Is(e, unix.EAGAIN) && !errors.Is(e, unix.EINTR) {
			f.Close()
			return nil, e
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}
func read(root *os.Root, s Scope) (journal, error) {
	var j journal
	f, e := root.OpenFile(journalName, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return j, e
	}
	defer f.Close()
	if e = private(f, false); e != nil {
		return j, e
	}
	raw, e := io.ReadAll(io.LimitReader(f, maxJournalBytes+1))
	if e != nil || len(raw) > maxJournalBytes {
		return j, ErrInvalid
	}
	if json.Unmarshal(raw, &j) != nil {
		return j, ErrInvalid
	}
	canonical, _ := json.Marshal(j)
	if !bytes.Equal(canonical, raw) {
		return j, ErrInvalid
	}
	if e = j.validate(s); e != nil {
		return j, e
	}
	if e = f.Sync(); e != nil {
		return j, errors.Join(ErrUnknown, e)
	}
	return j, nil
}
func save(root *os.Root, dir *os.File, j journal, initial bool) (err error) {
	if err = j.validate(j.Scope); err != nil {
		return err
	}
	raw, err := json.Marshal(j)
	if err != nil || len(raw) > maxJournalBytes {
		return ErrInvalid
	}
	name := ".service-" + uuid.NewString() + ".tmp"
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	owned := true
	defer func() {
		if owned {
			err = errors.Join(err, root.Remove(name))
		}
	}()
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if initial {
		err = unix.Renameat2(int(dir.Fd()), name, int(dir.Fd()), journalName, unix.RENAME_NOREPLACE)
	} else {
		err = root.Rename(name, journalName)
	}
	if err != nil {
		return err
	}
	owned = false
	return dir.Sync()
}
func Init(ctx context.Context, root *os.Root, s Scope) (View, error) {
	if !s.valid() {
		return View{}, ErrInvalid
	}
	dir, e := lock(ctx, root)
	if e != nil {
		return View{}, e
	}
	defer dir.Close()
	j, e := read(root, s)
	if e == nil {
		return j.View, dir.Sync()
	}
	if !errors.Is(e, os.ErrNotExist) {
		return View{}, e
	}
	entries, e := dir.ReadDir(-1)
	if e != nil {
		return View{}, e
	}
	if len(entries) != 0 {
		return View{}, ErrUnknown
	}
	if e = root.Mkdir("candidates", 0700); e != nil {
		return View{}, e
	}
	candidates, e := root.Open("candidates")
	if e != nil {
		return View{}, e
	}
	e = errors.Join(candidates.Chmod(0700), candidates.Sync(), candidates.Close())
	if e != nil {
		return View{}, e
	}
	j = journal{Version: 1, View: View{Scope: s, Records: []Record{}}}
	if e = save(root, dir, j, true); e != nil {
		return View{}, e
	}
	return j.View, nil
}
func Inspect(ctx context.Context, root *os.Root, s Scope) (View, error) {
	dir, e := lock(ctx, root)
	if e != nil {
		return View{}, e
	}
	defer dir.Close()
	j, e := read(root, s)
	if e != nil {
		return View{}, e
	}
	if e = dir.Sync(); e != nil {
		return View{}, e
	}
	if len(j.Records) > 0 {
		last := &j.Records[len(j.Records)-1]
		if last.State == projectrunner.Running {
			last.State = projectrunner.Unknown
			last.Reason = "operation_unconfirmed"
		}
	}
	if len(j.Operations) > 0 {
		last := &j.Operations[len(j.Operations)-1]
		if last.State == projectrunner.Running {
			last.State = projectrunner.Unknown
			last.Reason = "operation_unconfirmed"
		}
	}
	return j.View, nil
}
