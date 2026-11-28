//go:build windows

package projectwrapper

import (
	"context"
	"path/filepath"
	"puppeteer/backend/internal/platform/winprivate"
	"strings"
	"testing"
)

func TestWrapperServiceDefinitionAndIdentityGate(t *testing.T) {
	c := configFixture()
	name := filepath.Join(`C:\ProgramData\Next Terminal\publications`, c.Binding.Directory(), "wrapper-"+c.Publication.Source.AttemptID+".json")
	d, e := c.Definition(`C:\Program Files\Next Terminal\nt-app-runner.exe`, name, "LocalService")
	if e != nil {
		t.Fatal(e)
	}
	_, hash, _ := c.Encode()
	if d.Spec.StartMode != "manual" || d.Spec.Arguments[5] != hash || !strings.Contains(d.CommandLine, `"C:\ProgramData\Next Terminal`) {
		t.Fatal(d)
	}
	if _, e = c.Definition(d.Spec.Executable, name, "LocalSystem"); e == nil {
		t.Fatal("privileged application service")
	}
	if _, e = c.Definition(d.Spec.Executable, `C:\other.json`, "LocalService"); e == nil {
		t.Fatal("unbound config")
	}
	if e = winprivate.RequireApplicationIdentity(c.Binding.ReaderSID); e == nil {
		t.Skip("requires ordinary test account")
	}
	if _, e = prepareApplication(context.Background(), c.ServiceName(), name, hash, c.Binding.ReaderSID); e == nil {
		t.Fatal("unauthorized wrapper load")
	}
}
