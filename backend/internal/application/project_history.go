package application

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

type projectHistoryRow struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	PlanID      string    `json:"planId"`
	PlanName    string    `json:"planName"`
	UnitID      string    `json:"unitId"`
	UnitName    string    `json:"unitName"`
	Component   string    `json:"component"`
	Environment string    `json:"environment"`
	Version     string    `json:"version"`
	Mode        string    `json:"mode"`
	State       string    `json:"state"`
	CreatedAt   time.Time `json:"createdAt"`
	AssetName   string    `json:"assetName,omitempty"`
	Activity    string    `json:"activity,omitempty"`
}

// Page the union before loading the fixed names or resolving asset visibility.
const projectHistorySQL = `
WITH runs AS (
 SELECT id,plan_id,asset_id,state,created_at,queue_until,deadline,'file' AS kind,'release' AS activity
 FROM release_file_runs WHERE project_id=$1
 UNION ALL
 SELECT id,plan_id,asset_id,state,created_at,queue_until,deadline,'systemd',
 CASE WHEN scope->>'environmentOnly'='true' THEN 'runtime' ELSE 'release' END
 FROM release_service_runs WHERE project_id=$1
 UNION ALL
 SELECT id,plan_id,asset_id,state,started_at,NULL,deadline,'windows',
 CASE WHEN scope ? 'runtimeConsumerUnit' THEN 'runtime' WHEN prepared IS NULL THEN 'preparation' ELSE 'release' END
 FROM release_windows_runs WHERE project_id=$1
), page AS (
 SELECT * FROM runs WHERE ($2='' OR kind=$2) AND ($3::uuid IS NULL OR id=$3)
 ORDER BY created_at DESC,id DESC,kind LIMIT $4 OFFSET $5
)
SELECT r.id,r.kind,p.id,p.name,p.unit_id,p.snapshot->'unit'->>'name',p.snapshot->'component'->>'name',
 p.snapshot->'environment'->>'name',v.name,p.snapshot->'unit'->>'mode',
 CASE WHEN r.state='running' AND r.deadline<=now() THEN 'unknown'
      WHEN r.state='queued' AND r.queue_until<=now() THEN 'cancelled' ELSE r.state END,
 r.created_at,r.asset_id,r.activity
FROM page r JOIN release_plans p ON p.project_id=$1 AND p.id=r.plan_id
JOIN release_versions v ON v.id=p.release_version_id AND v.project_id=p.project_id
ORDER BY r.created_at DESC,r.id DESC,r.kind`

func (a *App) projectReleaseHistory(w http.ResponseWriter, r *http.Request) error {
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	args := r.URL.Query()
	page, size := 1, 25
	if args.Has("page") {
		page, err = strconv.Atoi(args.Get("page"))
		if err != nil || page < 1 || page > 100000 {
			return fault.Invalid
		}
	}
	if args.Has("size") {
		size, err = strconv.Atoi(args.Get("size"))
		if err != nil || size < 1 || size > 50 {
			return fault.Invalid
		}
	}
	projectID, kind := r.PathValue("id"), args.Get("kind")
	var runID *string
	if args.Has("runId") || args.Has("kind") {
		id := args.Get("runId")
		if !projectrelease.ValidID(id) || (kind != "file" && kind != "systemd" && kind != "windows") {
			return fault.Invalid
		}
		runID = &id
	}
	items := []projectHistoryRow{}
	hasNext := false
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		if _, err := projectrelease.New(a.db).Get(ctx, user.ID, projectID); err != nil {
			return err
		}
		rows, err := a.db.Rows(ctx, projectHistorySQL, projectID, kind, runID, size+1, (page-1)*size)
		if err != nil {
			return err
		}
		defer rows.Close()
		var assetIDs []string
		for rows.Next() {
			if len(items) == size {
				hasNext = true
				break
			}
			var item projectHistoryRow
			var assetID string
			if err = rows.Scan(&item.ID, &item.Kind, &item.PlanID, &item.PlanName, &item.UnitID, &item.UnitName,
				&item.Component, &item.Environment, &item.Version, &item.Mode, &item.State, &item.CreatedAt, &assetID, &item.Activity); err != nil {
				return err
			}
			items = append(items, item)
			assetIDs = append(assetIDs, assetID)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		names := make(map[string]string)
		for i, id := range assetIDs {
			name, known := names[id]
			if !known {
				asset, err := a.visibleWindowsAsset(ctx, user, id, sourceIP(r))
				if err != nil {
					return err
				}
				if asset != nil {
					name = asset.Name
				}
				names[id] = name
			}
			items[i].AssetName = name
			if name == "" {
				items[i].Activity = ""
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "hasNext": hasNext})
	return nil
}
