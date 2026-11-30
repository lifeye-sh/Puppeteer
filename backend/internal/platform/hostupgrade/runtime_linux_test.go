//go:build linux

package hostupgrade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProbeUpgradeRuntime(t *testing.T) {
	for _, tc := range []struct {
		name, pythonExit, systemdExit string
	}{
		{"supported", "0", "0"},
		{"old python", "1", "0"},
		{"unsupported transient properties", "0", "1"},
		{"both incompatible", "1", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			t.Setenv("PROBE_DIR", dir)
			t.Setenv("PYTHON_EXIT", tc.pythonExit)
			t.Setenv("SYSTEMD_EXIT", tc.systemdExit)
			for name, script := range map[string]string{
				"python3":     "printf '%s\\n' \"$@\" > \"$PROBE_DIR/python.args\"\nexit \"$PYTHON_EXIT\"",
				"systemd-run": "printf '%s\\n' \"$@\" > \"$PROBE_DIR/systemd.args\"\nexit \"$SYSTEMD_EXIT\"",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			err := probeUpgradeRuntime(context.Background())
			if tc.pythonExit == "0" && tc.systemdExit == "0" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "手动升级") ||
				strings.Contains(err.Error(), "Python 3.9") != (tc.pythonExit != "0") ||
				strings.Contains(err.Error(), "systemd") != (tc.systemdExit != "0") {
				t.Fatalf("unexpected runtime diagnosis: %v", err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "python.args"))
			if err != nil || !strings.HasPrefix(string(raw), "-c\n") || !strings.Contains(string(raw), "sys.version_info >= (3, 9)") {
				t.Fatalf("python version check: %q, %v", raw, err)
			}
			raw, err = os.ReadFile(filepath.Join(dir, "systemd.args"))
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
			if len(args) != 7 || !strings.HasPrefix(args[1], "--unit=puppeteer-launch-check-") || !strings.HasSuffix(args[1], ".service") {
				t.Fatalf("unexpected probe invocation: %v", args)
			}
			want := []string{"--collect", args[1], "--property=Restart=on-failure", "--property=RestartSec=3",
				"--property=TimeoutStopSec=900", "--property=UMask=0077", "/bin/true"}
			if !slices.Equal(args, want) {
				t.Fatalf("unexpected probe properties: %v", args)
			}
			launch := upgradeUnitCommand(context.Background(), "actual.service", "/path/runner", "upgrade-run", "--config", "/path/config")
			want[1] = "--unit=actual.service"
			want = append(want[:6], "/path/runner", "upgrade-run", "--config", "/path/config")
			if !slices.Equal(launch.Args[1:], want) {
				t.Fatalf("unexpected upgrade runner invocation: %v", launch.Args)
			}
		})
	}
}

func TestProbeUpgradeRuntimeHonorsDeadline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "python3"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := probeUpgradeRuntime(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected caller deadline, got %v", err)
	}
}
