//go:build linux

package projectservicejob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
)

// Confirm reads a terminal journal and verifies the current publication and
// owned service under the execution lock. It never retries or repairs effects.
func Confirm(ctx context.Context, root *os.Root, s Scope, q Request) (Receipt, error) {
	var empty Receipt
	digest, e := q.Digest(s)
	if e != nil {
		return empty, e
	}
	dir, e := lock(ctx, root)
	if e != nil {
		return empty, e
	}
	defer dir.Close()
	journal, e := read(root, s)
	if e != nil {
		return empty, e
	}
	if len(journal.Records) == 0 {
		return empty, ErrUnknown
	}
	r := journal.Records[len(journal.Records)-1]
	if r.RequestSHA256 != digest || r.Request.Files.Binding != q.Files.Binding || r.State != projectrunner.Succeeded && r.State != projectrunner.Failed || !s.EnvironmentOnly && r.Installed == nil {
		return empty, ErrUnknown
	}
	receipt, e := r.Receipt(s)
	if e != nil {
		return empty, e
	}
	driver := nativeDriver{}
	if s.EnvironmentOnly {
		if e = driver.Verify(ctx, s, *r.Desired); e != nil {
			return empty, e
		}
		if e = dir.Sync(); e != nil {
			return empty, e
		}
		return receipt, ctx.Err()
	}
	if e = driver.Verify(ctx, s, *r.Installed); e != nil {
		return empty, e
	}
	state, e := projectsystemd.Inspect(ctx, r.Installed.Definition)
	if e != nil {
		return empty, e
	}
	expected := "disabled"
	if r.Installed.Enabled {
		expected = "enabled"
	}
	if state.UnitFileState != expected || state.Job != "" || state.NeedDaemonReload {
		return empty, ErrConflict
	}
	if r.Current == nil {
		if state.ActiveState != "inactive" || state.MainPID != 0 || state.ControlPID != 0 {
			return empty, ErrConflict
		}
	} else {
		if r.Current.Definition != r.Installed.Definition {
			return empty, ErrInvalid
		}
		if e = driver.Health(ctx, *r.Current); e != nil {
			return empty, e
		}
	}
	if e = dir.Sync(); e != nil {
		return empty, e
	}
	return receipt, ctx.Err()
}
