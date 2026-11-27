//go:build windows

package projectwindowsjob

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"puppeteer/backend/internal/platform/projectscm"
	"puppeteer/backend/internal/platform/winprivate"
	"time"
)

// ResolveInterruptedExecution observes only the registered immutable versions.
// It never installs, replaces, starts, stops, or deletes a service.
func ResolveInterruptedExecution(ctx context.Context, root *os.Root, s Scope, q ExecutionQuery, authorize func(context.Context) error) (Record, error) {
	if q.Validate(s) != nil || authorize == nil {
		return Record{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return Record{}, e
	}
	if e := authorize(ctx); e != nil {
		return Record{}, e
	}
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return Record{}, e
	}
	defer tree.Close()
	lock, e := tree.Lock(ctx, "execution.lock")
	if e != nil {
		return Record{}, e
	}
	defer lock.Close()
	return recoverExecution(ctx, s, q, diskStore{tree, s}, nativeRecovery{nativeDriver{s}}, authorize)
}

type nativeRecovery struct{ nativeDriver }

func (d nativeRecovery) InspectVersion(ctx context.Context, v Version) (projectscm.Snapshot, error) {
	snapshot, e := projectscm.Inspect(ctx, v.Spec)
	if errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return snapshot, errServiceAbsent
	}
	return snapshot, e
}
