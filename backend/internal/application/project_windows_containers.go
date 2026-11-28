package application

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/wincontainer"
)

type windowsContainerRun struct {
	ID      string                `json:"id"`
	Action  string                `json:"action"`
	State   string                `json:"state"`
	Updated time.Time             `json:"updatedAt"`
	Receipt *wincontainer.Receipt `json:"receipt,omitempty"`
}

func (a *App) routesProjectWindowsContainers(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	for _, method := range []string{"GET", "POST"} {
		h(method+" /api/projects/{id}/plans/{planId}/windows-containers", func(w http.ResponseWriter, r *http.Request) error {
			w.Header().Set("Cache-Control", "no-store")
			u, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			p, id, asset := r.PathValue("id"), r.PathValue("planId"), r.URL.Query().Get("assetId")
			if !wincontainer.ID(asset) {
				return fault.Invalid
			}
			ctx := r.Context()
			auth := a.projectProbeAuthorization(sourceIP(r))
			var plan projectrelease.ReleasePlanDetail
			err = a.db.Within(ctx, func(c context.Context) error {
				var e error
				plan, e = service.ReleasePlan(c, u.ID, p, id)
				if e != nil {
					return e
				}
				return auth(c, u.ID, asset)
			})
			if err != nil {
				return err
			}
			if plan.Snapshot.Unit.Mode != "windows-container" || plan.Snapshot.Unit.TargetOS != "windows" || plan.Snapshot.Unit.TargetArch != "amd64" || len(plan.Snapshot.Variables) != 0 || plan.Snapshot.Runtime != nil {
				return fault.Conflict
			}
			targetMember := false
			for _, t := range plan.Snapshot.Targets {
				if t.AssetID == asset {
					targetMember = true
					break
				}
			}
			if !targetMember {
				return fault.Invalid
			}
			if r.Method == "GET" {
				rows, e := a.db.Rows(ctx, `SELECT id,action,state,updated_at,receipt FROM release_windows_container_runs WHERE project_id=$1 AND plan_id=$2 AND asset_id=$3 ORDER BY created_at DESC LIMIT 30`, p, id, asset)
				if e != nil {
					return e
				}
				items := []windowsContainerRun{}
				for rows.Next() {
					var item windowsContainerRun
					if e = rows.Scan(&item.ID, &item.Action, &item.State, &item.Updated, &item.Receipt); e != nil {
						rows.Close()
						return e
					}
					items = append(items, item)
				}
				rows.Close()
				if e = rows.Err(); e != nil {
					return e
				}
				available := false
				if target, e := a.connectivity.ResolveAgentProbe(ctx, asset); e == nil {
					_, e = a.connectivity.WindowsContainerScope(ctx, target, p, plan.UnitID)
					available = e == nil
				}
				writeJSON(w, 200, map[string]any{"items": items, "agentReady": available})
				return nil
			}
			var in struct {
				RunID    string `json:"runId"`
				Action   string `json:"action"`
				ReviewID string `json:"reviewId"`
			}
			if err = decode(w, r, &in); err != nil {
				return err
			}
			if !wincontainer.ID(in.RunID) || (in.Action != "deploy" && in.Action != "check" && in.Action != "rollback" && in.Action != "resume") {
				return fault.Invalid
			}
			authorize := func(c context.Context) error {
				validate := func(tx context.Context) error {
					return service.ValidatePlanReview(tx, u.ID, p, id, in.ReviewID, projectrelease.ReviewAuthorize(auth))
				}
				if a.db.InTransaction(c) {
					return validate(c)
				}
				return a.db.Within(c, validate)
			}
			if err = authorize(ctx); err != nil {
				return err
			}
			target, err := a.connectivity.ResolveAgentProbe(ctx, asset)
			if err != nil {
				return err
			}
			scope, err := a.connectivity.WindowsContainerScope(ctx, target, p, plan.UnitID)
			if err != nil {
				return err
			}
			var m wincontainer.Message
			var finished *windowsContainerRun
			var attempt time.Time
			err = a.db.Within(ctx, func(c context.Context) error {
				if e := authorize(c); e != nil {
					return e
				}
				if _, e := a.db.Exec(c, `SELECT pg_advisory_xact_lock(hashtextextended($1,161))`, asset); e != nil {
					return e
				}
				var row windowsContainerRun
				var originalActor string
				e := a.db.Row(c, `SELECT id,action,state,updated_at,receipt,request,actor_id FROM release_windows_container_runs WHERE id=$1 AND project_id=$2 AND plan_id=$3 AND asset_id=$4 FOR UPDATE`, in.RunID, p, id, asset).Scan(&row.ID, &row.Action, &row.State, &row.Updated, &row.Receipt, &m, &originalActor)
				if e == nil {
					if m.Scope != scope || m.AgentID != target.AgentID || in.Action != "resume" && in.Action != row.Action {
						return fault.Conflict
					}
					if row.State == "succeeded" || row.State == "failed" {
						finished = &row
						return nil
					}
					if in.Action != "resume" || row.State == "running" && time.Since(row.Updated) < 4*time.Minute {
						return fault.Conflict
					}
					e = a.db.Row(c, `UPDATE release_windows_container_runs SET state='running',updated_at=clock_timestamp() WHERE id=$1 RETURNING updated_at`, in.RunID).Scan(&attempt)
					if e != nil {
						return e
					}
				} else {
					if !errors.Is(e, pgx.ErrNoRows) {
						return e
					}
					if in.Action == "resume" {
						return fault.Conflict
					}
					_, data, e := service.ArtifactData(c, u.ID, p, plan.Snapshot.Artifact.ArtifactID)
					if e != nil {
						return e
					}
					spec, e := wincontainer.ReadManifest(data, plan.Snapshot.Artifact.SHA256)
					if e != nil || !spec.Valid(scope) {
						return problem(422, "container_manifest_invalid", "容器清单与本机授权不匹配，请核对镜像仓库、端口和数据卷。")
					}
					m = wincontainer.Message{Type: wincontainer.Stream, RunID: in.RunID, PlanID: id, AssetID: asset, AgentID: target.AgentID, Scope: scope, Action: in.Action, Manifest: spec, Snapshot: plan.SnapshotSHA256, CandidateSnapshot: plan.SnapshotSHA256, Candidate: in.RunID}
					var last wincontainer.Message
					e = a.db.Row(c, `SELECT request FROM release_windows_container_runs WHERE unit_id=$1 AND asset_id=$2 AND action IN ('deploy','rollback') AND state='succeeded' ORDER BY updated_at DESC,id DESC LIMIT 1`, scope.UnitID, asset).Scan(&last)
					if e != nil && !errors.Is(e, pgx.ErrNoRows) {
						return e
					}
					if last.Candidate != "" {
						if last.AgentID != target.AgentID || last.Scope != scope {
							return fault.Conflict
						}
						m.Previous = last.Candidate
					}
					if in.Action == "rollback" {
						if last.Previous == "" {
							return fault.Conflict
						}
						var prior wincontainer.Message
						if e = a.db.Row(c, `SELECT request FROM release_windows_container_runs WHERE id=$1 AND project_id=$2 AND unit_id=$3 AND asset_id=$4 AND action='deploy' AND state='succeeded'`, last.Previous, p, scope.UnitID, asset).Scan(&prior); e != nil {
							return e
						}
						if !reflect.DeepEqual(prior.Manifest, spec) || prior.Scope != scope || prior.AgentID != target.AgentID {
							return problem(409, "container_rollback_mismatch", "请选择包含上一健康镜像及配置的固定计划。")
						}
						m.Candidate, m.CandidateSnapshot = prior.Candidate, prior.Snapshot
					}
					e = a.db.Row(c, `INSERT INTO release_windows_container_runs(id,project_id,plan_id,unit_id,asset_id,agent_id,actor_id,action,state,request) VALUES($1,$2,$3,$4,$5,$6,$7,$8,'running',$9) RETURNING updated_at`, in.RunID, p, id, scope.UnitID, asset, target.AgentID, u.ID, m.Action, m).Scan(&attempt)
					if e != nil {
						return e
					}
				}
				return a.audit.Detail(c, u.ID, "project.windows-container."+in.Action, requestID(r), sourceIP(r), map[string]string{"projectId": p, "planId": id, "assetId": asset, "runId": in.RunID, "reviewId": in.ReviewID})
			})
			if err != nil {
				return err
			}
			if finished != nil {
				writeJSON(w, 200, finished)
				return nil
			}
			return a.dispatchWindowsContainer(w, r, target, m, attempt, authorize, u.ID)
		})
	}
}
func (a *App) dispatchWindowsContainer(w http.ResponseWriter, r *http.Request, target connectivity.AgentProbeTarget, m wincontainer.Message, attempt time.Time, guard func(context.Context) error, actor string) error {
	receipt, err := a.connectivity.RunWindowsContainer(r.Context(), target, m, guard)
	if err != nil {
		receipt = wincontainer.Receipt{RunID: m.RunID, State: "unknown", Reason: "inspect_required"}
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	c, done := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer done()
	var updated time.Time
	err = a.db.Within(c, func(ctx context.Context) error {
		if e := a.db.Row(ctx, `UPDATE release_windows_container_runs SET state=$2,receipt=$3,updated_at=clock_timestamp() WHERE id=$1 AND state='running' AND updated_at=$4 RETURNING updated_at`, m.RunID, receipt.State, raw, attempt).Scan(&updated); e != nil {
			return e
		}
		return a.audit.Detail(ctx, actor, "project.windows-container.result", requestID(r), sourceIP(r), map[string]string{"projectId": m.Scope.ProjectID, "runId": m.RunID, "state": receipt.State, "reason": receipt.Reason})
	})
	if err != nil {
		return err
	}
	if err = guard(r.Context()); err != nil {
		return err
	}
	writeJSON(w, 200, windowsContainerRun{ID: m.RunID, Action: m.Action, State: receipt.State, Updated: updated, Receipt: &receipt})
	return nil
}
