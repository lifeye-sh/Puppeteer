//go:build linux

package projectservicejob

import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectenvironment"
)

func writeEnvironment(ctx context.Context, root *os.Root, q Request, data []byte) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	if q.EnvironmentSize == 0 || q.VerifyEnvironment(data) != nil {
		return "", ErrInvalid
	}
	name := "environment-" + q.Files.Binding.RequestID + ".env"
	f, e := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return "", e
	}
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = private(f, false)
	}
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return "", e
	}
	dir, e := root.Open(".")
	if e != nil {
		return "", e
	}
	e = errors.Join(dir.Sync(), dir.Close())
	if e != nil {
		return "", e
	}
	return filepath.Join(root.Name(), name), ctx.Err()
}
func verifyEnvironment(ctx context.Context, v Version) error {
	raw, e := readEnvironment(ctx, v)
	clear(raw)
	return e
}
func readEnvironment(ctx context.Context, v Version) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if v.EnvironmentSize == 0 {
		if v.Spec.EnvironmentFile != "" {
			return nil, ErrInvalid
		}
		return nil, nil
	}
	if !filepath.IsAbs(v.Spec.EnvironmentFile) {
		return nil, ErrInvalid
	}
	root, e := os.OpenRoot(filepath.Dir(v.Spec.EnvironmentFile))
	if e != nil {
		return nil, e
	}
	defer root.Close()
	dir, e := root.Open(".")
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	if e = private(dir, true); e != nil {
		return nil, e
	}
	f, e := root.OpenFile(filepath.Base(v.Spec.EnvironmentFile), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	if e = private(f, false); e != nil {
		return nil, e
	}
	raw, e := io.ReadAll(io.LimitReader(f, projectenvironment.MaxBytes+1))
	if e != nil {
		return nil, e
	}
	if e = projectenvironment.Verify(v.Publication.Source.AttemptID, v.EnvironmentSHA256, v.EnvironmentSize, raw); e != nil {
		clear(raw)
		return nil, e
	}
	return raw, nil
}
