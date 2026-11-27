package application

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"strings"
	"time"

	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

func (a *App) routesProjectWindowsPlan(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	a.routesProjectWindowsRuns(h)
	h("POST /api/projects/{id}/plans/{planId}/windows-compatibility", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in struct {
			AssetID        string `json:"assetId"`
			SnapshotSHA256 string `json:"snapshotSha256"`
		}
		if err = decode(w, r, &in); err != nil {
			return err
		}
		if !projectrelease.ValidID(in.AssetID) {
			return fault.Invalid
		}
		in.AssetID = strings.ToLower(in.AssetID)
		service := projectrelease.New(a.db)
		var out projectrelease.WindowsPlanCompatibility
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			plan, e := service.ReleasePlan(ctx, user.ID, r.PathValue("id"), r.PathValue("planId"))
			if e != nil {
				return e
			}
			if e = service.AuthorizeEnvironment(ctx, user.ID, r.PathValue("id"), plan.Snapshot.Environment.ID, "deploy"); e != nil {
				return e
			}
			plan, e = service.ReleasePlan(ctx, user.ID, r.PathValue("id"), r.PathValue("planId"))
			if e != nil {
				return e
			}
			if plan.SnapshotSHA256 != in.SnapshotSHA256 || plan.Snapshot.Unit.TargetOS != "windows" || plan.Snapshot.Unit.Mode != "windows-service" {
				return fault.Conflict
			}
			found := false
			for _, target := range plan.Snapshot.Targets {
				if target.AssetID == in.AssetID {
					found = true
				}
			}
			if !found {
				return fault.Invalid
			}
			if _, e = a.projectTargetAsset(ctx, user, in.AssetID, sourceIP(r)); e != nil {
				return e
			}
			var target *projectrelease.WindowsPlanTarget
			resolved, e := a.connectivity.ResolveAgentWindowsPreparation(ctx, in.AssetID, plan.Snapshot.ProjectID, plan.UnitID)
			if e == nil {
				target = &projectrelease.WindowsPlanTarget{RunnerID: resolved.AgentID, Platform: resolved.Capability.Platform, Scope: resolved.Scope, RetentionSupported: resolved.RetentionSupported}
				executionErr := a.connectivity.CheckAgentWindowsExecution(ctx, connectivity.AgentWindowsExecutionTarget{AgentWindowsPreparationTarget: resolved})
				if executionErr != nil && !windowsCapabilityUnavailable(executionErr) {
					return executionErr
				}
				target.ExecutionAllowed = executionErr == nil
				if e = a.connectivity.CheckAgentWindowsPreparation(ctx, resolved); e != nil {
					return e
				}
			} else if !windowsCapabilityUnavailable(e) {
				return e
			}
			out = projectrelease.CheckWindowsPlan(plan, in.AssetID, target)
			out.CheckedAt = time.Now().UTC()
			// Read-only inspection does not consume an approval or reserve an asset.
			// Audit failure rolls back the inspection event and returns no report.
			return a.audit.Detail(ctx, user.ID, "project.windows.compatibility_checked", requestID(r), sourceIP(r), map[string]string{"projectId": plan.Snapshot.ProjectID, "planId": plan.ID, "snapshotSha256": plan.SnapshotSHA256})
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
}

func windowsCapabilityUnavailable(err error) bool {
	return errors.Is(err, projectrunner.ErrUnsupported) || errors.Is(err, fault.Conflict) || errors.Is(err, pgx.ErrNoRows) || errors.Is(err, connectivity.ErrAgentOffline)
}
