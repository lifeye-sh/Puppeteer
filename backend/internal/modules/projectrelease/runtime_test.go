package projectrelease

import (
	"strings"
	"testing"
)

func runtimeFixture(os, mode string) (Unit, *RuntimeConfig) {
	unit := Unit{UnitInput: UnitInput{TargetOS: os, Mode: mode}}
	cfg := &RuntimeConfig{Process: &ProcessConfig{Executable: "/usr/bin/node", WorkingDirectory: "/opt/订单 app", Arguments: []string{"server.js", "", "hello world", "$(literal);&"}, StartTimeoutSeconds: 60, StopTimeoutSeconds: 30}, Health: HealthConfig{Kind: "none"}}
	if os == "windows" {
		cfg.Process.Executable = `C:\Program Files\nodejs\node.exe`
		cfg.Process.WorkingDirectory = `D:\应用\current`
	}
	if mode == "task" {
		cfg.Process.RunTimeoutSeconds = 3600
	}
	return unit, cfg
}
func TestRuntimeTargetPaths(t *testing.T) {
	for _, tc := range []struct {
		os, path string
		valid    bool
	}{
		{"linux", "/opt/app/bin", true}, {"linux", "/opt/中文 app", true}, {"linux", "app/bin", false}, {"linux", "/opt/../bin", false}, {"linux", "//host/path", false}, {"linux", "/opt/./bin", false}, {"linux", "/opt/line\nbreak", false},
		{"windows", `C:\Program Files\app.exe`, true}, {"windows", `D:/应用/current`, true}, {"windows", `C:\`, true}, {"windows", `C:app.exe`, false}, {"windows", `\\host\share\app.exe`, false}, {"windows", `\\?\C:\app.exe`, false}, {"windows", `C:\a\..\app.exe`, false}, {"windows", `C:\app.exe:stream`, false}, {"windows", `C:\folder.\app.exe`, false}, {"windows", `C:\NUL.txt`, false}, {"windows", `C:\COM1`, false}, {"windows", `C:\app*.exe`, false}, {"windows", `"C:\app.exe"`, false}, {"windows", `/opt/app`, false},
	} {
		t.Run(tc.os+tc.path, func(t *testing.T) {
			if validTargetPath(tc.path, tc.os) != tc.valid {
				t.Fatal(tc)
			}
		})
	}
}
func TestRuntimeValidation(t *testing.T) {
	for _, mode := range []string{"kubernetes", "windows-container"} {
		unit := Unit{UnitInput: UnitInput{TargetOS: "windows", Mode: mode}}
		if ValidateRuntime(unit, &RuntimeConfig{Health: HealthConfig{Kind: "none"}}) == nil {
			t.Fatalf("accepted unit runtime for manifest-based mode %s", mode)
		}
	}
	for _, os := range []string{"linux", "windows"} {
		unit, cfg := runtimeFixture(os, "task")
		if err := ValidateRuntime(unit, cfg); err != nil {
			t.Fatal(os, err)
		}
	}
	for _, change := range []func(*RuntimeConfig){
		func(c *RuntimeConfig) { c.Process = nil }, func(c *RuntimeConfig) { c.Process.Arguments = nil },
		func(c *RuntimeConfig) { c.Process.Arguments = make([]string, 65) }, func(c *RuntimeConfig) { c.Process.Arguments = []string{strings.Repeat("a", 2049)} },
		func(c *RuntimeConfig) {
			c.Process.Arguments = make([]string, 64)
			for i := range c.Process.Arguments {
				c.Process.Arguments[i] = strings.Repeat("a", 2048)
			}
		},
		func(c *RuntimeConfig) { c.Process.Arguments = []string{"nul\x00arg"} }, func(c *RuntimeConfig) { c.Process.StartTimeoutSeconds = 0 },
		func(c *RuntimeConfig) { c.Process.StopTimeoutSeconds = 601 }, func(c *RuntimeConfig) { c.Process.RunTimeoutSeconds = 1 },
		func(c *RuntimeConfig) { c.Health.Port = 80 }, func(c *RuntimeConfig) { c.Health.Kind = "command" },
	} {
		unit, cfg := runtimeFixture("linux", "systemd")
		change(cfg)
		if ValidateRuntime(unit, cfg) == nil {
			t.Fatal("invalid runtime accepted", cfg)
		}
	}
	unit, cfg := runtimeFixture("windows", "windows-service")
	cfg.Health = HealthConfig{Kind: "http", Port: 8080, Path: "/health/live", ExpectedStatus: 200, TimeoutSeconds: 5, IntervalSeconds: 10, Attempts: 6}
	if err := ValidateRuntime(unit, cfg); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"http://evil/health", "//evil/path", "/health?token=x", "/health#fragment", "/a\r\nb", "/a%0d%0ab", `/a\b`, "/bad path"} {
		copy := *cfg
		copy.Health.Path = path
		if ValidateRuntime(unit, &copy) == nil {
			t.Fatal("invalid health path", path)
		}
	}
	for _, mode := range []string{"files", "iis-static", "iis-aspnet", "docker-compose"} {
		unit.Mode = mode
		if ValidateRuntime(unit, cfg) == nil {
			t.Fatal("managed mode accepted process", mode)
		}
		if ValidateRuntime(unit, &RuntimeConfig{Health: HealthConfig{Kind: "none"}}) != nil {
			t.Fatal("none health rejected", mode)
		}
	}
	for _, mode := range []string{"task", "desktop"} {
		unit, cfg := runtimeFixture("windows", mode)
		cfg.Health = HealthConfig{Kind: "tcp", Port: 80, TimeoutSeconds: 5, IntervalSeconds: 10, Attempts: 1}
		if ValidateRuntime(unit, cfg) == nil {
			t.Fatal("unsupported health accepted", mode)
		}
	}
}
