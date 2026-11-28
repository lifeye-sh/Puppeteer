package projectsystemd

import (
	"errors"
	"strings"
	"testing"
)

func fixtureSpec() Spec {
	return Spec{Identity: Identity{ProjectID: "12345678-1234-1234-1234-123456789abc", UnitID: "22345678-1234-1234-1234-123456789abc", Name: "acceptance"}, Executable: "/opt/pdr service %/app", WorkingDirectory: "/opt/pdr service %", Arguments: []string{}, User: "nobody", Group: "nogroup", Restart: "on-failure", StartTimeoutSeconds: 5, StopTimeoutSeconds: 2, MemoryMaxBytes: 128 << 20, TasksMax: 64, CPUQuotaPercent: 100}
}

func TestDefinitionBoundsAndEscaping(t *testing.T) {
	s := fixtureSpec()
	s.Arguments = []string{"", "two words", `a"b`, `a\b`, "$HOME", "${USER}", "%n", "; touch /tmp/never"}
	d, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	if d.Receipt.Identity != s.Identity || digest([]byte(d.Content)) != d.Receipt.SHA256 {
		t.Fatal(d)
	}
	for _, part := range []string{`"$$HOME"`, `"$${USER}"`, `"%%n"`, `""`, `WorkingDirectory=/opt/pdr service %%`, `KillMode=control-group`, `NoNewPrivileges=yes`, `ProtectSystem=strict`} {
		if !strings.Contains(d.Content, part) {
			t.Fatal("missing escaped setting", part)
		}
	}
	for _, change := range []func(*Spec){func(s *Spec) { s.Identity.Name = "x.service\nUser=root" }, func(s *Spec) { s.User = "root" }, func(s *Spec) { s.Group = "root" }, func(s *Spec) { s.Executable = "/bin/../bin/app" }, func(s *Spec) { s.WorkingDirectory = "/opt/app\nUser=root" }, func(s *Spec) { s.Arguments = []string{"x\nUser=root"} }, func(s *Spec) { s.MemoryMaxBytes = 0 }, func(s *Spec) { s.Restart = "invalid" }} {
		bad := s
		change(&bad)
		if _, err := Render(bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
}

func TestDefinitionExpandedSizeRejectedBeforeInstallation(t *testing.T) {
	s := fixtureSpec()
	for i := 0; i < 64; i++ {
		s.Arguments = append(s.Arguments, strings.Repeat("\\", 1024))
	}
	if _, err := Render(s); !errors.Is(err, ErrInvalid) {
		t.Fatal("escaped unit exceeded metadata limit", err)
	}
}

func TestDefinitionEnvironmentFileUsesLiteralPath(t *testing.T) {
	s := fixtureSpec()
	s.EnvironmentFile = "/var/lib/private env %/service.env"
	d, e := Render(s)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(d.Content, "EnvironmentFile=/var/lib/private env %%/service.env\n") || strings.Contains(d.Content, "EnvironmentFile=\"") {
		t.Fatal("environment path quoting changed")
	}
	for _, name := range []string{"/var/lib/*.env", "/var/lib/env\nUser=root", "relative.env"} {
		s.EnvironmentFile = name
		if _, e = Render(s); e == nil {
			t.Fatal("unsafe environment path")
		}
	}
}
