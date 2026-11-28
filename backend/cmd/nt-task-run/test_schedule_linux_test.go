//go:build linux

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
)

func makeTaskTestDirectory(path string) error { return os.Mkdir(path, 0700) }
func activateNativeTestSchedule(ctx context.Context, name, exe, state string, out io.Writer) (func() error, error) {
	if err := registerSystemdTimer(ctx, name, exe, state, 15, out); err != nil {
		return nil, err
	}
	cleanup := func() error { return removeSystemdTimer(context.Background(), name, exe, state, out) }
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "start", name+".service")
	cmd.Stderr = out
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		cleanup()
		return nil, err
	}
	return cleanup, nil
}
