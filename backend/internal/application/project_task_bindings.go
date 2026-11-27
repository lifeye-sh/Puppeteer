package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

type taskBinding struct {
	ID         string     `json:"id"`
	ReviewID   string     `json:"reviewId,omitempty"`
	AssetID    string     `json:"assetId"`
	Owner      string     `json:"owner"`
	NextAt     *time.Time `json:"nextAt"`
	CurrentRun string     `json:"currentRun,omitempty"`
	Queued     bool       `json:"queued"`
	LastPoll   *time.Time `json:"lastPoll"`
	Revoked    bool       `json:"revoked"`
	Registered bool       `json:"registered"`
}

const bindingColumns = `id,asset_id,owner,next_at,coalesce(current_run::text,''),queued,last_poll,definition_sha256 IS NOT NULL,revoked,coalesce(review_id::text,'')`

func scanTaskBinding(row interface{ Scan(...any) error }) (taskBinding, error) {
	var b taskBinding
	err := row.Scan(&b.ID, &b.AssetID, &b.Owner, &b.NextAt, &b.CurrentRun, &b.Queued, &b.LastPoll, &b.Registered, &b.Revoked, &b.ReviewID)
	return b, err
}

func (a *App) routesTaskBindings(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const p = "/api/projects/{id}/plans/{planId}/task-bindings"
	h("GET "+p, a.listTaskBindings)
	h("POST "+p, a.createTaskBinding)
	h("POST "+p+"/{bindingId}/run", a.changeTaskBinding)
	h("POST "+p+"/{bindingId}/resolve", a.changeTaskBinding)
	h("DELETE "+p+"/{bindingId}", a.changeTaskBinding)
	h("POST /api/project-task-bindings/{bindingId}/poll", a.machineTaskPoll)
	h("POST /api/project-task-bindings/{bindingId}/result", a.machineTaskResult)
}
func digestTask(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func (a *App) checkTaskDispatch(ctx context.Context, r *http.Request, user *identity.User, plan projectrelease.ReleasePlanDetail, asset, review string) error {
	svc := projectrelease.New(a.db)
	if err := svc.ValidatePlanReview(ctx, user.ID, r.PathValue("id"), plan.ID, review, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))); err != nil {
		return err
	}
	plan, err := svc.ReleasePlan(ctx, user.ID, r.PathValue("id"), plan.ID)
	if err != nil {
		return err
	}
	s := plan.Snapshot
	if plan.ConfigurationChanged || len(s.Variables) != 0 || s.Runtime == nil || s.Runtime.Process == nil || s.Runtime.TaskResult == nil || projectrelease.ValidateRuntime(s.Unit, s.Runtime) != nil || !projecttaskoutput.ValidNames(s.Runtime.TaskResult.RequiredFiles) {
		return fault.Conflict
	}
	if !slices.ContainsFunc(s.Targets, func(t projectrelease.PlanTarget) bool { return t.AssetID == asset }) {
		return fault.Denied
	}
	_, err = a.projectTargetAsset(ctx, user, asset, sourceIP(r))
	return err
}

func (a *App) listTaskBindings(w http.ResponseWriter, r *http.Request) error {
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	var out = struct {
		Bindings []taskBinding    `json:"bindings"`
		Events   []map[string]any `json:"events"`
	}{[]taskBinding{}, []map[string]any{}}
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		plan, err := a.taskArchiveAccess(ctx, r, user)
		if err != nil {
			return err
		}
		rows, err := a.db.Rows(ctx, `SELECT `+bindingColumns+` FROM release_task_bindings WHERE project_id=$1 AND plan_id=$2 ORDER BY created_at,id`, r.PathValue("id"), plan.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			b, e := scanTaskBinding(rows)
			if e != nil {
				return e
			}
			out.Bindings = append(out.Bindings, b)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = a.db.Rows(ctx, `SELECT e.run_id,e.binding_id,e.scheduled_at,e.state,e.trigger_kind FROM release_task_occurrences e JOIN release_task_bindings b ON b.id=e.binding_id WHERE b.project_id=$1 AND b.plan_id=$2 ORDER BY e.scheduled_at DESC,e.run_id LIMIT 50`, r.PathValue("id"), plan.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, b, state, trigger string
			var at time.Time
			if e := rows.Scan(&id, &b, &at, &state, &trigger); e != nil {
				return e
			}
			out.Events = append(out.Events, map[string]any{"runId": id, "bindingId": b, "at": at, "state": state, "trigger": trigger})
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, out)
	return nil
}

func (a *App) createTaskBinding(w http.ResponseWriter, r *http.Request) error {
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	var in struct {
		AssetID  string `json:"assetId"`
		ReviewID string `json:"reviewId,omitempty"`
		Snapshot string `json:"snapshotSha256"`
	}
	if err = decode(w, r, &in); err != nil {
		return err
	}
	if !projectrelease.ValidID(in.AssetID) {
		return fault.Invalid
	}
	packet := projecttaskoutput.BindingPacket{ID: uuid.NewString(), Token: identity.NewToken(), Owner: "manual"}
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		plan, err := a.taskArchiveAccess(ctx, r, user)
		if err != nil {
			return err
		}
		if plan.SnapshotSHA256 != in.Snapshot {
			return fault.Conflict
		}
		if err = a.checkTaskDispatch(ctx, r, user, plan, in.AssetID, in.ReviewID); err != nil {
			return err
		}
		project := r.PathValue("id")
		packet.Definition, err = json.Marshal(localTaskDefinition(plan))
		if err != nil {
			return err
		}
		var next *time.Time
		if s := plan.Snapshot.Runtime.TaskSchedule; s != nil {
			packet.Owner = s.Owner
			var now time.Time
			if err = a.db.Row(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
				return err
			}
			times, err := s.Preview(now)
			if err != nil {
				return err
			}
			if len(times) > 0 {
				next = &times[0]
			}
		}
		_, err = a.db.Exec(ctx, `INSERT INTO release_task_bindings(id,project_id,plan_id,asset_id,unit_id,actor_id,token_sha256,owner,next_at,review_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,NULLIF($10,'')::uuid)`, packet.ID, project, plan.ID, in.AssetID, plan.UnitID, user.ID, digestTask([]byte(packet.Token)), packet.Owner, next, in.ReviewID)
		if err != nil {
			return err
		}
		return a.audit.Detail(ctx, user.ID, "project.task-bindings.created", requestID(r), sourceIP(r), map[string]string{"bindingId": packet.ID, "projectId": project, "planId": plan.ID, "assetId": in.AssetID})
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, packet)
	return nil
}

func (a *App) changeTaskBinding(w http.ResponseWriter, r *http.Request) error {
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	id := r.PathValue("bindingId")
	if !canonicalHookID(id) {
		return fault.Invalid
	}
	var in struct {
		RunID     string `json:"runId,omitempty"`
		RequestID string `json:"requestId,omitempty"`
	}
	if r.Method != http.MethodDelete {
		if err = decode(w, r, &in); err != nil {
			return err
		}
	}
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		plan, err := a.taskArchiveAccess(ctx, r, user)
		if err != nil {
			return err
		}
		b, err := scanTaskBinding(a.db.Row(ctx, `SELECT `+bindingColumns+` FROM release_task_bindings WHERE id=$1 AND project_id=$2 AND plan_id=$3 FOR UPDATE`, id, r.PathValue("id"), plan.ID))
		if err != nil {
			return err
		}
		var action string
		switch {
		case r.Method == http.MethodDelete:
			if b.CurrentRun != "" {
				_, err = a.db.Exec(ctx, `UPDATE release_task_bindings SET revoked=true,queued=false WHERE id=$1`, id)
				action = "revoked"
				break
			}
			_, err = a.db.Exec(ctx, `DELETE FROM release_task_bindings WHERE id=$1`, id)
			action = "revoked"
		case r.Pattern == "POST /api/projects/{id}/plans/{planId}/task-bindings/{bindingId}/resolve":
			if b.CurrentRun == "" || b.CurrentRun != in.RunID {
				return fault.Conflict
			}
			_, err = a.db.Exec(ctx, `UPDATE release_task_occurrences SET state='unknown',finished_at=now() WHERE run_id=$1`, b.CurrentRun)
			if err != nil {
				return err
			}
			_, err = a.db.Exec(ctx, `UPDATE release_task_bindings SET current_run=NULL WHERE id=$1`, id)
			action = "resolved"
		default:
			if !canonicalHookID(in.RequestID) {
				return fault.Invalid
			}
			if err = a.checkTaskDispatch(ctx, r, user, plan, b.AssetID, b.ReviewID); err != nil {
				return err
			}
			if b.Revoked || b.Owner == "system" || !b.Registered {
				return fault.Conflict
			}
			var repeated bool
			if err = a.db.Row(ctx, `SELECT last_request_id IS NOT DISTINCT FROM $2::uuid FROM release_task_bindings WHERE id=$1`, id, in.RequestID).Scan(&repeated); err != nil {
				return err
			}
			if repeated {
				return nil
			}
			if b.Queued || b.CurrentRun != "" {
				return fault.Conflict
			}
			_, err = a.db.Exec(ctx, `UPDATE release_task_bindings SET queued=true,last_request_id=$2 WHERE id=$1`, id, in.RequestID)
			action = "queued"
		}
		if err != nil {
			return err
		}
		return a.audit.Detail(ctx, user.ID, "project.task-bindings."+action, requestID(r), sourceIP(r), map[string]string{"bindingId": id, "projectId": r.PathValue("id"), "planId": plan.ID})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (a *App) recordOccurrence(ctx context.Context, id string, at time.Time, trigger, state string) (string, error) {
	var run string
	if err := a.db.Row(ctx, `INSERT INTO release_task_occurrences(binding_id,scheduled_at,trigger_kind,state,finished_at) VALUES($1,$2,$3,$4,CASE WHEN $4='running' THEN NULL ELSE now() END) RETURNING run_id`, id, at, trigger, state).Scan(&run); err != nil {
		return "", err
	}
	_, err := a.db.Exec(ctx, `DELETE FROM release_task_occurrences WHERE binding_id=$1 AND state<>'running' AND run_id IN (SELECT run_id FROM release_task_occurrences WHERE binding_id=$1 AND state<>'running' ORDER BY scheduled_at DESC,run_id DESC OFFSET 100)`, id)
	return run, err
}
