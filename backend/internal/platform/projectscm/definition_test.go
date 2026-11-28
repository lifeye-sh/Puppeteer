package projectscm

import (
	"strings"
	"testing"
)

func fixture() Spec {
	return Spec{Identity: Identity{"12345678-1234-1234-1234-123456789abc", "22345678-1234-1234-1234-123456789abc", "orders"},
		DisplayName: "订单服务", Executable: `D:\应用 files\app.exe`, Arguments: []string{"", "two words", `a"b`, `a\b\`, "$HOME", "& whoami"},
		Account: "LocalService", StartMode: "manual", StartTimeoutSeconds: 30, StopTimeoutSeconds: 15}
}
func TestDefinitionValidation(t *testing.T) {
	for _, mode := range []string{"manual", "automatic", "delayed-auto"} {
		s := fixture()
		s.StartMode = mode
		d, err := Render(s)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(d.CommandLine, `"D:\应用 files\app.exe"`) || len(d.Receipt.SHA256) != 64 || !strings.Contains(d.Description, s.Identity.ProjectID) {
			t.Fatal(d)
		}
		again, _ := Render(s)
		if again.Receipt != d.Receipt {
			t.Fatal("unstable definition")
		}
		s.Arguments[0] = "changed"
		changed, _ := Render(s)
		if changed.Receipt == d.Receipt || d.Spec.Arguments[0] != "" {
			t.Fatal("mutable definition")
		}
	}
	for _, change := range []func(*Spec){
		func(s *Spec) { s.Account = "LocalSystem" }, func(s *Spec) { s.Account = `DOMAIN\user` },
		func(s *Spec) { s.Executable = `C:\Program.exe" & cmd.exe` }, func(s *Spec) { s.Executable = `C:\app.exe:stream` },
		func(s *Spec) { s.Executable = `\\server\app.exe` }, func(s *Spec) { s.Executable = `C:\apps\..\app.exe` },
		func(s *Spec) { s.Executable = `C:\%TEMP%\app.exe` }, func(s *Spec) { s.Executable = `C:\COM1.exe` },
		func(s *Spec) { s.Executable = `C:\apps.\app.exe` }, func(s *Spec) { s.Executable = "C:/app.exe" },
		func(s *Spec) { s.StartMode = "disabled" }, func(s *Spec) { s.Identity.Name = "spooler.service" },
		func(s *Spec) { s.DisplayName = "bad\nname" }, func(s *Spec) { s.Arguments = []string{"bad\x00arg"} },
		func(s *Spec) { s.Arguments = []string{"%PATH%"} },
		func(s *Spec) { s.StartTimeoutSeconds = 0 }, func(s *Spec) { s.StopTimeoutSeconds = 601 },
		func(s *Spec) { s.Arguments = make([]string, 65) },
	} {
		s := fixture()
		change(&s)
		if _, err := Render(s); err == nil {
			t.Fatal("invalid definition accepted", s)
		}
	}
}
