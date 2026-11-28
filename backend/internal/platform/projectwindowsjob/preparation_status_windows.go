//go:build windows

package projectwindowsjob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/winprivate"
	"time"
)

func InspectPreparation(ctx context.Context, root *os.Root, s Scope, q PreparationQuery, authorize func(context.Context) error) (PreparationStatus, error) {
	return withPreparationLock(ctx, root, s, q, authorize, false)
}

// AbandonPreparation requires the original lease to expire and a fresh
// authorization check. It never changes SCM or deletes prepared artifacts.
func AbandonPreparation(ctx context.Context, root *os.Root, s Scope, q PreparationQuery, authorize func(context.Context) error) (PreparationStatus, error) {
	return withPreparationLock(ctx, root, s, q, authorize, true)
}

func withPreparationLock(ctx context.Context, root *os.Root, s Scope, q PreparationQuery, authorize func(context.Context) error, abandon bool) (PreparationStatus, error) {
	if q.Validate(s) != nil || authorize == nil {
		return PreparationStatus{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return PreparationStatus{}, e
	}
	if e := authorize(ctx); e != nil {
		return PreparationStatus{}, e
	}
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return PreparationStatus{}, e
	}
	defer tree.Close()
	lock, e := tree.Lock(ctx, "execution.lock")
	if e != nil {
		return PreparationStatus{}, e
	}
	defer lock.Close()
	jobs, store := diskStore{tree, s}, preparationDisk{tree, s}
	if abandon {
		return abandonPreparation(ctx, s, q, jobs, store, authorize)
	}
	status, err := inspectPreparation(ctx, s, q, jobs, store, authorize)
	if err != nil || !s.EnvironmentOnly() || status.State != "ready" {
		return status, err
	}
	p, err := store.loadPreparation()
	if err != nil {
		return PreparationStatus{}, err
	}
	if err = (nativePreparation{root, s}).Verify(ctx, *p.Desired); err != nil {
		return PreparationStatus{}, err
	}
	return status, authorize(ctx)
}
