package application

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/projectrelease"
)

type planDriftTarget struct {
	AssetID      string     `json:"assetId"`
	Name         string     `json:"name"`
	Status       string     `json:"status"`
	RunID        string     `json:"runId,omitempty"`
	SourcePlanID string     `json:"sourcePlanId,omitempty"`
	Actual       string     `json:"actualSha256,omitempty"`
	Revision     int64      `json:"revision,omitempty"`
	ConfirmedAt  *time.Time `json:"confirmedAt,omitempty"`
}
type driftStorage struct{ runs, instances, actual, ended, consistent string }

func storageForDrift(snapshot projectrelease.PlanSnapshot) (driftStorage, bool) {
	switch snapshot.Unit.Mode {
	case "files", "docker-compose", "iis-static", "iis-aspnet", "iis-proxy":
		if snapshot.Unit.Mode == "files" && snapshot.Unit.TargetOS != "linux" {
			return driftStorage{}, false
		}
		return driftStorage{"release_file_runs", "release_file_instances", "CASE WHEN r.state='succeeded' THEN r.request->>'artifactSha256' ELSE COALESCE(r.receipt->>'currentArtifactSha256','') END", "ended_at", "TRUE"}, true
	case "systemd":
		if snapshot.Runtime != nil && snapshot.Runtime.Deployment != nil && snapshot.Runtime.Deployment.Systemd != nil && snapshot.Runtime.Deployment.Systemd.EnvironmentOnly {
			return driftStorage{}, false
		}
		return driftStorage{"release_service_runs", "release_service_instances", "r.receipt->>'currentArtifactSha256'", "ended_at", "i.current_artifact_sha256 = r.receipt->>'currentArtifactSha256'"}, true
	case "windows-service":
		if snapshot.Runtime != nil && snapshot.Runtime.Deployment != nil && snapshot.Runtime.Deployment.WindowsService != nil && snapshot.Runtime.Deployment.WindowsService.RuntimeConsumerUnit != "" {
			return driftStorage{}, false
		}
		return driftStorage{"release_windows_runs", "release_service_instances", "COALESCE(r.receipt->'current'->>'artifactSha256','')", "updated_at", "i.current_artifact_sha256 = COALESCE(r.receipt->'current'->>'artifactSha256','') AND r.prepared IS NOT NULL"}, true
	}
	return driftStorage{}, false
}
func classifyArtifactDrift(plan, source, expected, actual, outcome string, prior bool) string {
	if plan != source && prior && outcome == "succeeded" {
		return "superseded"
	}
	if expected == actual {
		return "matching"
	}
	if plan != source && !prior {
		return "not_deployed"
	}
	return "drifted"
}
func (a *App) routesProjectPlanDrift(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	h("GET /api/projects/{id}/plans/{planId}/drift", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		project, plan := r.PathValue("id"), r.PathValue("planId")
		var out struct {
			Expected             string            `json:"expectedSha256"`
			ConfigurationChanged bool              `json:"configurationChanged"`
			Mode                 string            `json:"mode"`
			Targets              []planDriftTarget `json:"targets"`
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			d, e := projectrelease.New(a.db).ReleasePlan(ctx, user.ID, project, plan)
			if e != nil {
				return e
			}
			out.Expected = d.Snapshot.Artifact.SHA256
			out.ConfigurationChanged = d.ConfigurationChanged
			out.Mode = d.Snapshot.Unit.Mode
			out.Targets = []planDriftTarget{}
			store, supported := storageForDrift(d.Snapshot)
			for _, t := range d.Snapshot.Targets {
				asset, e := a.projectTargetAsset(ctx, user, t.AssetID, sourceIP(r))
				if e != nil {
					return e
				}
				target := planDriftTarget{AssetID: asset.ID, Name: asset.Name, Status: "unverified"}
				if supported {
					// Only server-defined storage names and digest expressions are interpolated.
					// A recovered failed release can identify the previous artifact or its removal.
					query := `SELECT r.id,r.plan_id,r.state,` + store.actual + `,i.revision,r.` + store.ended + `,
                       EXISTS(SELECT 1 FROM ` + store.runs + ` old WHERE old.project_id=r.project_id AND old.plan_id=$4 AND old.asset_id=r.asset_id AND old.state='succeeded' AND old.receipt->>'state'='succeeded' AND old.` + store.ended + `<r.` + store.ended + `)
                       FROM ` + store.instances + ` i JOIN ` + store.runs + ` r USING(project_id,unit_id,asset_id)
                       JOIN release_plans p ON (p.id,p.project_id)=(r.plan_id,r.project_id)
                       WHERE i.project_id=$1 AND i.unit_id=$2 AND i.asset_id=$3 AND i.revision>0 AND NOT i.quarantined
                       AND NOT EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id)
                       AND r.state IN ('succeeded','failed') AND r.receipt->>'state'=r.state
                       AND r.receipt->>'revision'=i.revision::text AND r.receipt->'binding'->>'runnerId'=i.runner_id::text
                       AND r.receipt->'binding'->>'planSha256'=p.snapshot_sha256 AND ` + store.consistent + `
                       ORDER BY r.` + store.ended + ` DESC,r.id DESC LIMIT 1`
					var outcome string
					var prior bool
					e = a.db.Row(ctx, query, project, d.UnitID, t.AssetID, d.ID).Scan(&target.RunID, &target.SourcePlanID, &outcome, &target.Actual, &target.Revision, &target.ConfirmedAt, &prior)
					if e != nil && !errors.Is(e, pgx.ErrNoRows) {
						return e
					}
					if e == nil {
						target.Status = classifyArtifactDrift(d.ID, target.SourcePlanID, out.Expected, target.Actual, outcome, prior)
					}
				}
				out.Targets = append(out.Targets, target)
			}
			return nil
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
}
