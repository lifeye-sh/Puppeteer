//go:build windows

package main

import (
	"context"
	"golang.org/x/sys/windows"
	"io"
	"os/exec"
	"path/filepath"
	"puppeteer/backend/internal/platform/winprivate"
)

func makeTaskTestDirectory(path string) error { return winprivate.CreateDirectory(path) }
func activateNativeTestSchedule(ctx context.Context, name, exe, state string, out io.Writer) (func() error, error) {
	if err := registerWindowsSchedule(ctx, name, exe, state, 15, out); err != nil {
		return nil, err
	}
	cleanup := func() error { return removeWindowsSchedule(context.Background(), name, exe, state, out) }
	system, err := windows.GetSystemDirectory()
	if err != nil {
		cleanup()
		return nil, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(system, "schtasks.exe"), "/Run", "/TN", name)
	cmd.Stderr = out
	cmd.Stdout = out
	if err = cmd.Run(); err != nil {
		cleanup()
		return nil, err
	}
	return cleanup, nil
}
