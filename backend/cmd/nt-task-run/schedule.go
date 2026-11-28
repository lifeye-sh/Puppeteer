package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode"
)

func installTaskSchedule(ctx context.Context, args []string, out io.Writer) (int, error) {
	f := flag.NewFlagSet("install-schedule", flag.ContinueOnError)
	f.SetOutput(out)
	state := f.String("state", "", "absolute enrolled binding state")
	every := f.Int("every-minutes", 0, "system-owned interval in minutes")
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
	if b.Owner == "system" {
		if *every < 1 || *every > 1440 {
			return 2, errors.New("system ownership requires -every-minutes between 1 and 1440")
		}
	} else if *every != 0 {
		return 2, errors.New("the platform owns this schedule; omit -every-minutes")
	} else {
		*every = 1
	}
	exe, err := os.Executable()
	if err != nil {
		return 2, err
	}
	if strings.IndexFunc(exe+*state, unicode.IsControl) >= 0 {
		return 2, errors.New("scheduler paths cannot contain control characters")
	}
	name := "nt-pdr-task-" + b.ID
	if runtime.GOOS == "windows" {
		err = registerWindowsSchedule(ctx, name, exe, *state, *every, out)
	} else if runtime.GOOS == "linux" {
		err = registerSystemdTimer(ctx, name, exe, *state, *every, out)
	} else {
		err = errors.New("unsupported scheduling platform")
	}
	if err != nil {
		return 2, err
	}
	fmt.Fprintln(out, "installed", name)
	return 0, nil
}

func unitArgument(input string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(input) + `"`
}
func registerSystemdTimer(ctx context.Context, name, exe, state string, every int, out io.Writer) error {
	conf, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(conf, "systemd", "user")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	service, timer := systemdDefinitions(name, exe, state, every)
	// A retry may finish enabling its own exact unit files. Never overwrite
	// unrelated files or definitions owned by another local registration.
	for _, unit := range []struct{ extension, body string }{{".service", service}, {".timer", timer}} {
		path := filepath.Join(dir, name+unit.extension)
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(e, os.ErrExist) {
			old, err := readBoundedFile(path, 16<<10)
			if err != nil || string(old) != unit.body {
				return errors.New("existing systemd unit differs from this binding")
			}
			continue
		}
		if e != nil {
			return e
		}
		_, e = io.WriteString(f, unit.body)
		if e == nil {
			e = f.Sync()
		}
		if e = errors.Join(e, f.Close()); e != nil {
			return e
		}
	}
	for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", "--now", name + ".timer"}} {
		cmd := exec.CommandContext(ctx, "systemctl", args...)
		cmd.Stderr = out
		cmd.Stdout = out
		if err = cmd.Run(); err != nil {
			return err
		}
	}
	return nil
}

func systemdDefinitions(name, exe, state string, every int) (string, string) {
	service := "[Unit]\nDescription=Next-Terminal registered task " + name + "\n[Service]\nType=oneshot\nExecStart=" + unitArgument(exe) + " tick -state " + unitArgument(state) + "\n"
	timer := "[Unit]\nDescription=Schedule " + name + "\n[Timer]\nOnStartupSec=1min\nOnUnitActiveSec=" + strconv.Itoa(every) + "min\nAccuracySec=1s\n[Install]\nWantedBy=timers.target\n"
	return service, timer
}
