//go:build linux

package main

import (
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func createBindingState(path string, data []byte) error {
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return err
	}
	if os.Geteuid() == 0 || parent.Mode().Perm() != 0700 || parent.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("use a user-owned 0700 binding directory as a non-root account")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
func readBindingState(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Size() > 16<<10 {
		return nil, errors.New("invalid private binding state")
	}
	return io.ReadAll(io.LimitReader(f, (16<<10)+1))
}

func createResultFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}
func createTaskDirectory(path string) error { return os.Mkdir(path, 0700) }
