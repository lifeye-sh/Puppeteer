//go:build linux

package projectservicejob

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"time"
)

func Runtime(ctx context.Context, root *os.Root, s Scope, q Request) (RuntimeReceipt, error) {
	var out RuntimeReceipt
	digest, e := q.Digest(s)
	if e != nil {
		return out, e
	}
	dir, e := lock(ctx, root)
	if e != nil {
		return out, e
	}
	defer dir.Close()
	j, e := read(root, s)
	if e != nil {
		return out, e
	}
	if len(j.Records) == 0 {
		return out, ErrUnknown
	}
	r := j.Records[len(j.Records)-1]
	if r.RequestSHA256 != digest || r.State != projectrunner.Succeeded && r.State != projectrunner.Failed || r.Installed == nil {
		return out, ErrUnknown
	}
	out.Receipt, e = r.Receipt(s)
	if e != nil {
		return out, e
	}
	driver := nativeDriver{}
	if e = driver.Verify(ctx, s, *r.Installed); e != nil {
		return out, e
	}
	before, e := projectsystemd.Inspect(ctx, r.Installed.Definition)
	if e != nil {
		return out, e
	}
	if before.Job != "" || before.NeedDaemonReload || before.ControlPID != 0 || before.UnitFileState != "enabled" && before.UnitFileState != "disabled" {
		return out, ErrConflict
	}
	out.ActiveState = before.ActiveState
	out.MainPID = before.MainPID
	out.Restarts = before.NRestarts
	out.StartupEnabled = before.UnitFileState == "enabled"
	out.StartupMatches = out.StartupEnabled == r.Installed.Enabled
	if before.ActiveState == "active" && before.MainPID > 0 {
		out.Health = "not_configured"
		if r.Installed.Health.Kind != "none" {
			health := r.Installed.Health
			health.Attempts = 1
			health.Timeout = min(health.Timeout, 2*time.Second)
			e = projectprocess.WaitHealthy(ctx, health)
			if e == nil {
				out.Health = "healthy"
			} else if errors.Is(e, projectprocess.ErrHealth) {
				out.Health = "unhealthy"
			} else {
				return out, e
			}
		}
	} else if (before.ActiveState == "inactive" || before.ActiveState == "failed") && before.MainPID == 0 {
		out.Health = "not_running"
	} else {
		return out, ErrConflict
	}
	after, e := projectsystemd.Inspect(ctx, r.Installed.Definition)
	if e != nil {
		return out, e
	}
	if after.InvocationID != before.InvocationID || after.MainPID != before.MainPID || after.ActiveState != before.ActiveState || after.UnitFileState != before.UnitFileState || after.Job != "" || after.NeedDaemonReload {
		return out, ErrConflict
	}
	return out, ctx.Err()
}
