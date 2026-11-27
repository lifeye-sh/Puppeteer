//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/winprivate"
	"time"
)

func openDefinition(path string) (*os.File, error) { return os.Open(path) }
func acquireWorkingDirectory(root *os.Root, dir *os.File, configured string) (func(), error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	if token.IsElevated() || user.User.Sid.String() == "S-1-5-18" {
		return nil, errors.New("use a non-elevated task account")
	}
	actual, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	wanted, err := os.Stat(configured)
	if err != nil || !os.SameFile(actual, wanted) {
		return nil, errors.New("run from the frozen task working directory")
	}
	tree, err := winprivate.OpenUserTree(root)
	if err != nil {
		return nil, fmt.Errorf("private task directory %q: %w", root.Name(), err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	lock, err := tree.Lock(ctx, ".nt-task.lock")
	if err != nil {
		tree.Close()
		return nil, err
	}
	return func() { lock.Close(); tree.Close() }, nil
}
func publishWithoutReplacement(dir *os.File, pending, final string) error {
	return winprivate.PublishLocalResult(dir, pending, final)
}
func syncArchiveDirectory(dir *os.File) error {
	root, err := os.OpenRoot(filepath.Clean(dir.Name()))
	if err != nil {
		return err
	}
	defer root.Close()
	tree, err := winprivate.OpenUserTree(root)
	if err != nil {
		return fmt.Errorf("private result directory %q: %w", root.Name(), err)
	}
	defer tree.Close()
	return tree.Sync()
}
