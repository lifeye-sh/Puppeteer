package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func uninstallTaskSchedule(ctx context.Context, args []string, out io.Writer) (int, error) {
	f := flag.NewFlagSet("uninstall-schedule", flag.ContinueOnError)
	f.SetOutput(out)
	state := f.String("state", "", "absolute private enrollment file")
	if err := f.Parse(args); err != nil {
		return 2, err
	}
	if f.NArg() != 0 {
		return 2, errors.New("unexpected scheduler arguments")
	}
	b, _, err := loadBinding(*state)
	if err != nil {
		return 2, err
	}
	exe, err := os.Executable()
	if err != nil {
		return 2, err
	}
	name := "nt-pdr-task-" + b.ID
	if runtime.GOOS == "windows" {
		err = removeWindowsSchedule(ctx, name, exe, *state, out)
	} else if runtime.GOOS == "linux" {
		err = removeSystemdTimer(ctx, name, exe, *state, out)
	} else {
		err = errors.New("unsupported scheduling platform")
	}
	if err != nil {
		return 2, err
	}
	return 0, nil
}

func removeSystemdTimer(ctx context.Context, name, exe, state string, out io.Writer) error {
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(config, "systemd", "user")
	servicePath, timerPath := filepath.Join(dir, name+".service"), filepath.Join(dir, name+".timer")
	service, err := readBoundedFile(servicePath, 16<<10)
	if err != nil {
		return err
	}
	timer, err := readBoundedFile(timerPath, 16<<10)
	if err != nil {
		return err
	}
	wanted, _ := systemdDefinitions(name, exe, state, 1)
	if string(service) != wanted {
		return errors.New("systemd service no longer matches this binding")
	}
	matched := false
	for i := 1; i <= 1440; i++ {
		_, want := systemdDefinitions(name, exe, state, i)
		if string(timer) == want {
			matched = true
			break
		}
	}
	if !matched {
		return errors.New("systemd timer no longer matches this binding")
	}
	if strings.ContainsAny(name, "/\\") {
		return errors.New("invalid timer name")
	}
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "disable", "--now", name+".timer")
	cmd.Stderr = out
	cmd.Stdout = out
	if err = cmd.Run(); err != nil {
		return err
	}
	for _, path := range []string{timerPath, servicePath} {
		if err = os.Remove(path); err != nil {
			return err
		}
	}
	cmd = exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload")
	cmd.Stderr = out
	return cmd.Run()
}
