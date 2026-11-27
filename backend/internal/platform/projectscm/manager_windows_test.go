//go:build windows

package projectscm

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/platform/winprivate"
	"reflect"
	"testing"
)

func TestWindowsCommandLineRoundTrip(t *testing.T) {
	s := fixture()
	d, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	args, err := windows.DecomposeCommandLine(d.CommandLine)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{s.Executable}, s.Arguments...)
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("command line changed arguments: got %#v, want %#v", args, want)
	}
}
func TestWindowsServiceConfigurationDrift(t *testing.T) {
	d, _ := Render(fixture())
	expected := config(d)
	if !sameConfig(expected, expected) {
		t.Fatal("same config refused")
	}
	for _, change := range []func(*mgr.Config){
		func(c *mgr.Config) { c.BinaryPathName += " --other" },
		func(c *mgr.Config) { c.Description = "unowned" },
		func(c *mgr.Config) { c.ServiceStartName = "LocalSystem" },
		func(c *mgr.Config) { c.ServiceType = windows.SERVICE_WIN32_SHARE_PROCESS },
		func(c *mgr.Config) { c.DelayedAutoStart = true },
		func(c *mgr.Config) { c.Dependencies = []string{"OtherService"} },
		func(c *mgr.Config) { c.SidType = windows.SERVICE_SID_TYPE_NONE },
	} {
		changed := expected
		change(&changed)
		if sameConfig(changed, expected) {
			t.Fatal("external configuration accepted", changed)
		}
	}
}
func TestWindowsSCMDeniesNonSystemCaller(t *testing.T) {
	if winprivate.RequireLocalSystem() == nil {
		t.Skip("refusal test requires non-System caller")
	}
	if _, err := ApplicationSID(context.Background(), fixture()); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	for _, fn := range []func(context.Context, Spec) (Snapshot, error){Inspect, Start, Stop} {
		if _, err := fn(context.Background(), fixture()); !errors.Is(err, ErrDenied) {
			t.Fatal(err)
		}
	}
	if _, err := Install(context.Background(), fixture()); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if _, err := Replace(context.Background(), fixture(), fixture()); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
}
