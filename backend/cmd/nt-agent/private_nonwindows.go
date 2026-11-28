//go:build !windows

package main

import (
	"errors"
	"io"
	"os"
)

func readPrivate(path string) ([]byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 16384 {
		return nil, errors.New("credential file must be regular, max 16 KiB, mode 0600 or stricter")
	}
	return io.ReadAll(io.LimitReader(f, 16385))
}

func createPrivate(path string, raw []byte) error {
	if len(raw) > 16384 {
		return errors.New("config exceeds 16 KiB")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
