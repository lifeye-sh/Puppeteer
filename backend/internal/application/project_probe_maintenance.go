package application

import (
	"context"
	"log/slog"
	"puppeteer/backend/internal/modules/projectrelease"
	"time"
)

const probeExpiryPageSize = 25

type probeExpiryResult struct {
	Next                               projectrelease.ProbeExpiryCursor
	Examined, Changed, Skipped, Failed int
}

// One bounded pass. Each record owns its transaction so an audit failure cannot
// roll back another record or stop the cursor advancing. No network is invoked.
func (a *App) expireProjectProbes(ctx context.Context, after projectrelease.ProbeExpiryCursor) (probeExpiryResult, error) {
	out := probeExpiryResult{Next: after}
	store := a.projectProbeStore()
	page, err := store.ExpiredProbeRuns(ctx, after, probeExpiryPageSize)
	if err != nil {
		return out, err
	}
	for _, key := range page {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		c, cancel := context.WithTimeout(ctx, time.Second)
		changed, skipped, e := store.ExpireAvailable(c, key.ProjectID, key.RunID)
		cancel()
		out.Examined++
		out.Next = key
		if e != nil {
			out.Failed++
		} else if skipped {
			out.Skipped++
		} else if changed {
			out.Changed++
		}
	}
	if len(page) < probeExpiryPageSize {
		out.Next = projectrelease.ProbeExpiryCursor{}
	}
	return out, ctx.Err()
}

// RunProjectProbeMaintenance is supervised by StartBackgroundServices. It runs
// immediately at startup/resume, then every five seconds without overlapping
// passes. Cancellation ends the current transaction before backup can proceed.
// Restarted controllers wait for persisted deadlines, never replay queued work.
func (a *App) RunProjectProbeMaintenance(ctx context.Context) {
	var cursor projectrelease.ProbeExpiryCursor
	var fileCursor projectrelease.FileExpiryCursor
	var operationCursor projectrelease.ServiceExpiryCursor
	var serviceCursor projectrelease.ServiceExpiryCursor
	var buildCursor projectrelease.BuildCursor
	for ctx.Err() == nil {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		result, err := a.expireProjectProbes(c, cursor)
		cancel()
		cursor = result.Next
		filesCtx, filesCancel := context.WithTimeout(ctx, 5*time.Second)
		fileResult, fileErr := a.projectFileStore("", "internal").ExpirePage(filesCtx, fileCursor)
		fileCursor = fileResult.Next
		if e := a.projectFileStore("", "internal").ExpireFileOperations(filesCtx); e != nil && ctx.Err() == nil {
			slog.Error("project file operation expiry incomplete")
		}
		filesCancel()
		servicesCtx, servicesCancel := context.WithTimeout(ctx, 5*time.Second)
		serviceResult, serviceErr := a.projectServiceStore("", "internal").ExpirePage(servicesCtx, serviceCursor)
		serviceCursor = serviceResult.Next
		servicesCancel()
		windowsCtx, windowsCancel := context.WithTimeout(ctx, 5*time.Second)
		windowsErr := a.windowsStore("", "internal").ExpireWindows(windowsCtx)
		windowsCancel()
		if windowsErr != nil && ctx.Err() == nil {
			slog.Error("Windows service expiry incomplete; reservations retained")
		}
		if (serviceErr != nil || serviceResult.Failed > 0) && ctx.Err() == nil {
			slog.Error("project service expiry incomplete; reservations retained")
		}
		opsCtx, opsCancel := context.WithTimeout(ctx, 5*time.Second)
		opsResult, opsErr := a.projectServiceStore("", "internal").ExpireOperationPage(opsCtx, operationCursor)
		operationCursor = opsResult.Next
		opsCancel()
		if (opsErr != nil || opsResult.Failed > 0) && ctx.Err() == nil {
			slog.Error("project service operation expiry incomplete; reservations retained")
		}
		if !a.config.ProjectReleaseDisabled {
			// Build refresh performs GET requests only; a restart never submits or stops
			// a build. A bounded page/cursor prevents one unreachable source starving all.
			buildCtx, buildCancel := context.WithTimeout(ctx, 12*time.Second)
			work, next, buildErr := projectrelease.New(a.db).PendingBuilds(buildCtx, buildCursor)
			if buildErr == nil {
				for _, v := range work {
					if buildCtx.Err() != nil {
						break
					}
					item, end := context.WithTimeout(buildCtx, 2*time.Second)
					_, _, _ = a.manageProjectBuild(item, v.ActorID, v.ProjectID, v.RunID, "refresh", 0, "", "internal")
					end()
					buildCursor = projectrelease.BuildCursor{ProjectID: v.ProjectID, RunID: v.RunID}
				}
				if buildCtx.Err() == nil {
					buildCursor = next
				}
			}
			buildCancel()
		}
		if (fileErr != nil || fileResult.Failed > 0) && ctx.Err() == nil {
			slog.Error("project file expiry incomplete; reservations retained")
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil || result.Failed > 0 {
			// Do not log errors/records: they can contain DB input, requests or secrets.
			slog.Error("project probe expiry incomplete; pending records retained", "examined", result.Examined, "changed", result.Changed, "skipped", result.Skipped, "failed", result.Failed)
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
