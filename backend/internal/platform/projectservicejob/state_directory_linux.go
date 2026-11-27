//go:build linux

package projectservicejob

import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectenvironment"
	"puppeteer/backend/internal/platform/projectsystemd"
	"syscall"
)

func stateDirectoryKnown(j journal) bool {
	for _, r := range j.Records {
		if r.Installed != nil && r.Installed.Spec.PersistentData {
			return true
		}
	}
	return false
}
func checkStateDirectory(ctx context.Context, s Scope, known bool) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := projectsystemd.SupportsStateDirectory(ctx); e != nil {
		return e
	}
	if e := checkedDirectory("/var/lib"); e != nil {
		return e
	}
	parent, e := os.OpenRoot("/var/lib")
	if e != nil {
		return e
	}
	defer parent.Close()
	name := filepath.Base(s.identity().StateDirectory())
	st, e := parent.Lstat(name)
	if errors.Is(e, os.ErrNotExist) && !known {
		_, e = availableDisk("/var/lib", 32<<20, false)
		return e
	}
	if e != nil {
		return e
	}
	if !known || !st.IsDir() || st.Mode().Perm() != 0700 {
		return ErrScope
	}
	f, e := parent.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e = f.Stat()
	if e != nil {
		return e
	}
	native, ok := st.Sys().(*syscall.Stat_t)
	if !ok || native.Uid != s.UID || native.Gid != s.GID || st.Mode() != os.ModeDir|0700 {
		return ErrScope
	}
	for _, key := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, e = unix.Fgetxattr(int(f.Fd()), key, nil)
		if !errors.Is(e, unix.ENODATA) && !errors.Is(e, unix.ENOTSUP) {
			return ErrScope
		}
	}
	return nil
}
func checkStateEnvironment(q Request, environment []byte) error {
	if !q.Spec.PersistentData {
		return nil
	}
	variables, e := projectenvironment.Decode(environment)
	if e != nil {
		return e
	}
	for _, v := range variables {
		if v.Name == "STATE_DIRECTORY" {
			return ErrInvalid
		}
	}
	return nil
}
