//go:build !linux

package projectservicejob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectsystemd"
)

type nativeDriver struct{ environment []byte }

func pruneVersions(context.Context, *os.Root, *os.File, *journal, int, func() error) error {
	return ErrUnsupported
}

func Preflight(context.Context, *os.Root, Scope, Request, []byte) ([]PreflightCheck, error) {
	return nil, ErrUnsupported
}

func lock(context.Context, *os.Root) (*os.File, error)       { return nil, ErrUnsupported }
func read(*os.Root, Scope) (journal, error)                  { return journal{}, ErrUnsupported }
func save(*os.Root, *os.File, journal, bool) error           { return ErrUnsupported }
func Init(context.Context, *os.Root, Scope) (View, error)    { return View{}, ErrUnsupported }
func Inspect(context.Context, *os.Root, Scope) (View, error) { return View{}, ErrUnsupported }
func Confirm(context.Context, *os.Root, Scope, Request) (Receipt, error) {
	return Receipt{}, ErrUnsupported
}
func Logs(context.Context, *os.Root, Scope, Request) (LogsReceipt, error) {
	return LogsReceipt{}, ErrUnsupported
}
func (nativeDriver) Prepare(context.Context, *os.Root, Scope, Request, []byte) (Version, error) {
	return Version{}, ErrUnsupported
}
func (nativeDriver) Verify(context.Context, Scope, Version) error { return ErrUnsupported }
func (nativeDriver) Install(context.Context, projectsystemd.Spec) (projectsystemd.Receipt, error) {
	return projectsystemd.Receipt{}, ErrUnsupported
}
func (nativeDriver) Replace(context.Context, projectsystemd.Receipt, projectsystemd.Spec) (projectsystemd.Receipt, error) {
	return projectsystemd.Receipt{}, ErrUnsupported
}
func (nativeDriver) Start(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	return projectsystemd.Snapshot{}, ErrUnsupported
}
func (nativeDriver) Stop(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	return projectsystemd.Snapshot{}, ErrUnsupported
}
func (nativeDriver) Enable(context.Context, projectsystemd.Receipt, bool) (projectsystemd.Snapshot, error) {
	return projectsystemd.Snapshot{}, ErrUnsupported
}
func (nativeDriver) Health(context.Context, Version) error { return ErrUnsupported }
