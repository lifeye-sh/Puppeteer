package application

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/automation"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

func nativeProjectTaskBinding(r *http.Request) bool {
	if r.Method != "POST" || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Authorization")) != 1 || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.Path != r.URL.EscapedPath() {
		return false
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/project-task-bindings/")
	id, suffix, has := strings.Cut(path, "/")
	_, err := nativeBearer(r)
	return ok && has && canonicalHookID(id) && (suffix == "poll" || suffix == "result") && err == nil
}

type taskMachine struct {
	user    *identity.User
	plan    projectrelease.ReleasePlanDetail
	binding taskBinding
	digest  string
}

// Check the grant before acquiring a project lock, then recheck it under that
// lock so a revocation cannot race an assignment or archive commit.
func (a *App) taskMachine(ctx context.Context, r *http.Request) (taskMachine, error) {
	var m taskMachine
	if a.config.ProjectReleaseDisabled || !nativeProjectTaskBinding(r) {
		return m, fault.Denied
	}
	bearer, _ := nativeBearer(r)
	hash := digestTask([]byte(bearer))
	id := r.PathValue("bindingId")
	var actor, project, planID string
	err := a.db.Row(ctx, `SELECT actor_id,project_id,plan_id FROM release_task_bindings WHERE id=$1 AND NOT revoked AND token_sha256=$2`, id, hash).Scan(&actor, &project, &planID)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, fault.Denied
	}
	if err != nil {
		return m, err
	}
	subject, err := a.identity.Subject(ctx, actor)
	if err != nil {
		return m, err
	}
	if !subject.Enabled {
		return m, fault.Denied
	}
	m.user = &subject.User
	if err = a.allowed(ctx, m.user, "project.manage"); err != nil {
		return m, err
	}
	r.SetPathValue("id", project)
	r.SetPathValue("planId", planID)
	m.plan, err = a.taskArchiveAccess(ctx, r, m.user)
	if err != nil {
		return m, err
	}
	m.binding, err = scanTaskBinding(a.db.Row(ctx, `SELECT `+bindingColumns+` FROM release_task_bindings WHERE id=$1 AND NOT revoked AND token_sha256=$2 FOR UPDATE`, id, hash))
	if errors.Is(err, pgx.ErrNoRows) {
		return m, fault.Denied
	}
	if err != nil {
		return m, err
	}
	raw, err := json.Marshal(localTaskDefinition(m.plan))
	if err != nil {
		return m, err
	}
	m.digest = digestTask(raw)
	return m, nil
}

func (a *App) machineTaskPoll(w http.ResponseWriter, r *http.Request) error {
	if !nativeProjectTaskBinding(r) {
		return fault.Denied
	}
	var input projecttaskoutput.Poll
	if err := decode(w, r, &input); err != nil {
		return err
	}
	var assignment = projecttaskoutput.Assignment{Action: "idle"}
	err := a.db.Within(r.Context(), func(ctx context.Context) error {
		m, err := a.taskMachine(ctx, r)
		if err != nil {
			return err
		}
		if m.digest != input.DefinitionSHA256 || m.plan.SnapshotSHA256 != input.SnapshotSHA256 || m.plan.ID != input.PlanID {
			return fault.Conflict
		}
		b := m.binding
		if err = a.checkTaskDispatch(ctx, r, m.user, m.plan, b.AssetID, b.ReviewID); err != nil {
			if b.CurrentRun != "" && input.Mode == "tick" && (errors.Is(err, fault.Conflict) || errors.Is(err, fault.Denied)) {
				assignment = projecttaskoutput.Assignment{Action: "upload", RunID: b.CurrentRun}
				return nil
			}
			return err
		}
		if input.Mode != "register" && input.Mode != "tick" {
			return fault.Invalid
		}
		if input.Mode == "tick" && !b.Registered {
			return fault.Conflict
		}
		var now time.Time
		if err = a.db.Row(ctx, `UPDATE release_task_bindings SET last_poll=clock_timestamp(),definition_sha256=$2 WHERE id=$1 RETURNING last_poll`, b.ID, m.digest).Scan(&now); err != nil {
			return err
		}
		if input.Mode == "register" {
			return nil
		}
		if b.CurrentRun != "" {
			assignment = projecttaskoutput.Assignment{Action: "upload", RunID: b.CurrentRun}
		}
		trigger, at := "", now
		if b.Owner == "system" {
			trigger = "system"
		}
		if b.Owner == "platform" && b.NextAt != nil && !b.NextAt.After(now) {
			s := m.plan.Snapshot.Runtime.TaskSchedule
			following, err := automation.NextOccurrences(s.Cron, s.Timezone, now, 1)
			if err != nil {
				return err
			}
			if _, err = a.db.Exec(ctx, `UPDATE release_task_bindings SET next_at=$2 WHERE id=$1`, b.ID, following[0]); err != nil {
				return err
			}
			trigger, at = "platform", *b.NextAt
			if b.CurrentRun == "" && now.Sub(at) >= time.Minute && s.Misfire == "skip" {
				if _, err = a.recordOccurrence(ctx, b.ID, at, trigger, "missed"); err != nil {
					return err
				}
				trigger = ""
				// A missed interval can end in an occurrence due in the current minute.
				// Preserve that occurrence while skipping the older backlog.
				recent, e := automation.NextOccurrences(s.Cron, s.Timezone, now.Truncate(time.Minute).Add(-time.Nanosecond), 1)
				if e != nil {
					return e
				}
				if !recent[0].After(now) {
					trigger, at = "platform", recent[0]
				}
			}
		}
		if b.Queued {
			if trigger != "" {
				if _, err = a.recordOccurrence(ctx, b.ID, at, trigger, "overlap"); err != nil {
					return err
				}
			}
			trigger, at = "manual", now
			if _, err = a.db.Exec(ctx, `UPDATE release_task_bindings SET queued=false WHERE id=$1`, b.ID); err != nil {
				return err
			}
		}
		if trigger == "" {
			return nil
		}
		if b.CurrentRun != "" {
			_, err = a.recordOccurrence(ctx, b.ID, at, trigger, "overlap")
			return err
		}
		run, err := a.recordOccurrence(ctx, b.ID, at, trigger, "running")
		if err != nil {
			return err
		}
		if _, err = a.db.Exec(ctx, `UPDATE release_task_bindings SET current_run=$2 WHERE id=$1`, b.ID, run); err != nil {
			return err
		}
		assignment = projecttaskoutput.Assignment{Action: "run", RunID: run}
		return a.audit.Detail(ctx, m.user.ID, "project.task-bindings.dispatched", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "planId": m.plan.ID, "bindingId": b.ID, "runId": run, "trigger": trigger})
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, assignment)
	return nil
}

func (a *App) machineTaskResult(w http.ResponseWriter, r *http.Request) error {
	if !nativeProjectTaskBinding(r) {
		return fault.Denied
	}
	var m taskMachine
	err := a.db.Within(r.Context(), func(ctx context.Context) error { var e error; m, e = a.taskMachine(ctx, r); return e })
	if err != nil {
		return err
	}
	if r.Header.Get("Content-Type") != "application/zip" {
		return fault.Invalid
	}
	release, ok := a.tryHeavy()
	if !ok {
		return problem(429, "task_archive_busy", "任务结果处理繁忙")
	}
	defer release()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, projecttaskoutput.MaxArchiveBytes))
	if err != nil {
		return fault.Invalid
	}
	receipt, err := projecttaskoutput.InspectArchive(r.Context(), data, m.plan.ID, m.plan.SnapshotSHA256, *m.plan.Snapshot.Runtime.TaskResult)
	if err != nil {
		return err
	}
	if receipt.DefinitionSHA256 != m.digest {
		return fault.Conflict
	}
	digest := digestTask(data)
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		live, err := a.taskMachine(ctx, r)
		if err != nil {
			return err
		}
		if live.binding.CurrentRun != receipt.RunID {
			var replay bool
			if err = a.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_task_archives WHERE source_binding_id=$1 AND run_id=$2 AND sha256=$3 AND plan_id=$4)`, live.binding.ID, receipt.RunID, digest, live.plan.ID).Scan(&replay); err != nil {
				return err
			}
			if replay {
				return nil
			}
			return fault.Conflict
		}
		if err = a.storeTaskArchive(ctx, r, r.PathValue("id"), live.plan, live.user, receipt, digest, data, live.binding.ID); err != nil {
			return err
		}
		if live.binding.Owner == "platform" && live.binding.NextAt != nil {
			var now time.Time
			if err = a.db.Row(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
				return err
			}
			if !live.binding.NextAt.After(now) {
				schedule := live.plan.Snapshot.Runtime.TaskSchedule
				upcoming, e := automation.NextOccurrences(schedule.Cron, schedule.Timezone, now, 1)
				if e != nil {
					return e
				}
				if _, e = a.recordOccurrence(ctx, live.binding.ID, *live.binding.NextAt, "platform", "overlap"); e != nil {
					return e
				}
				if _, e = a.db.Exec(ctx, `UPDATE release_task_bindings SET next_at=$2 WHERE id=$1`, live.binding.ID, upcoming[0]); e != nil {
					return e
				}
			}
		}
		if _, err = a.db.Exec(ctx, `UPDATE release_task_occurrences SET state=$2,finished_at=clock_timestamp() WHERE run_id=$1 AND binding_id=$3 AND state='running'`, receipt.RunID, receipt.Status, live.binding.ID); err != nil {
			return err
		}
		// A failed process cleanup retains the reservation until an operator confirms the host is idle.
		if receipt.Status == "unknown" {
			return nil
		}
		_, err = a.db.Exec(ctx, `UPDATE release_task_bindings SET current_run=NULL WHERE id=$1`, live.binding.ID)
		return err
	})
	if err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}
