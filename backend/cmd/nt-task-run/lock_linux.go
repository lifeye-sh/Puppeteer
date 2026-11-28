//go:build linux

package main

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
	"puppeteer/backend/internal/platform/projectprocess"
)

func openDefinition(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
}

func publishWithoutReplacement(dir *os.File, pending, final string) error {
	fd := int(dir.Fd())
	return unix.Renameat2(fd, pending, fd, final, unix.RENAME_NOREPLACE)
}

func lockWorkingDirectory(dir *os.File, configured string) error {
	if os.Geteuid() == 0 {
		return projectprocess.ErrPrivilege
	}
	actual, err := dir.Stat()
	if err != nil {
		return err
	}
	expected, err := os.Stat(configured)
	if err != nil || !os.SameFile(expected, actual) || actual.Mode().Perm() != 0700 || actual.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("run from the configured private working directory owned by the task user (0700)")
	}
	if err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
		return errors.New("another local task is running in this working directory")
	}
	return err
}

func acquireWorkingDirectory(_ *os.Root, dir *os.File, configured string) (func(), error) {
	return func() {}, lockWorkingDirectory(dir, configured)
}
func syncArchiveDirectory(dir *os.File) error { return dir.Sync() }
