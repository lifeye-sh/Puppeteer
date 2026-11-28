package application

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

func (q repairRequest) prepareExecution(c context.Context, v repairCase, p projectrelease.ReleasePlanDetail) (*repairCase, error) {
	if v.State == "dispatched" && slices.Contains([]string{"succeeded", "failed", "cancelled"}, v.Outcome) {
		return nil, nil
	}
	if v.State != "ready" && v.State != "dispatched" || v.Decision == nil || v.Allowed != v.Decision.Action || !time.Now().Before(v.Expires) || p.ConfigurationChanged || p.SnapshotSHA256 != v.Snapshot {
		return nil, fault.Conflict
	}
	if e := q.a.aiRepairEnabled(c); e != nil {
		return nil, e
	}
	if e := q.review(c, v.Review); e != nil {
		return nil, e
	}
	s, e := q.source(c, v.Source.ID)
	if e != nil {
		return nil, e
	}
	if s != v.Source || !repairCanRun(s, v.Allowed) {
		return nil, fault.Conflict
	}
	if v.State == "ready" {
		if _, e = q.a.db.Exec(c, "UPDATE release_ai_repairs SET state='dispatched' WHERE id=$1", v.ID); e != nil {
			return nil, e
		}
		if e = q.audit(c, v.ID, "dispatched", map[string]string{"sourceRunId": s.ID, "action": v.Allowed}); e != nil {
			return nil, e
		}
	}
	return &v, nil
}

// Consume only replies to an exact prompt previously sent by the operator.
// A crash can recheck the case. The underlying operation uses the same durable
// idempotency key and a second worker can only resume that same operation.
func (a *App) processNextAIRepair(c context.Context) error {
	q := repairRequest{a: a}
	var id string
	var attempt int
	e := a.db.Row(c, `WITH candidate AS (
 SELECT f.id FROM release_ai_repairs f JOIN release_plans p ON p.id=f.plan_id
 WHERE f.auto_apply AND NOT f.worker_done AND f.worker_attempts<3 AND f.expires_at>clock_timestamp() AND f.next_attempt<=clock_timestamp()
 AND (f.state IN ('ready','dispatched') OR f.state='awaiting_model' AND EXISTS (
 SELECT 1 FROM ai_turns t JOIN ai_conversations a ON a.id=t.conversation_id WHERE a.user_id=f.actor_id AND t.user_id=f.actor_id
 AND a.context_type='project-unit' AND a.context_id=p.unit_id::text AND t.prompt=f.prompt AND t.state='succeeded' AND t.created_at>=f.created_at AND t.created_at<f.expires_at))
 ORDER BY f.next_attempt,f.id LIMIT 1 FOR UPDATE OF f SKIP LOCKED)
 UPDATE release_ai_repairs f SET worker_attempts=worker_attempts+1,next_attempt=clock_timestamp()+interval '2 minutes' FROM candidate
 WHERE f.id=candidate.id RETURNING f.id,f.project_id,f.plan_id,f.actor_id,host(f.source_ip),f.worker_attempts`).Scan(&id, &q.project, &q.plan, &q.actor, &q.ip, &attempt)
	if e != nil {
		return e
	}
	q.request = id
	var dispatch *repairCase
	e = a.db.Within(c, func(tx context.Context) error {
		var locked string
		if err := a.db.Row(tx, "SELECT id FROM release_projects WHERE id=$1 FOR UPDATE", q.project).Scan(&locked); err != nil {
			return err
		}
		if err := a.sourceActor(tx, q.actor); err != nil {
			return err
		}
		p, err := a.recoveryAccess(tx, q.actor, q.project, q.plan, q.ip)
		if err != nil {
			return err
		}
		load := func() (repairCase, error) {
			return readRepair(a.db.Row(tx, repairQuery+" WHERE f.id=$1 FOR UPDATE OF f", id), q.actor)
		}
		v, err := load()
		if err != nil {
			return err
		}
		if v.State == "awaiting_model" {
			if err = q.importDecision(tx, v, p); err != nil {
				return err
			}
			v, err = load()
			if err != nil {
				return err
			}
		}
		if v.State != "ready" && v.State != "dispatched" {
			return nil
		}
		dispatch, err = q.prepareExecution(tx, v, p)
		return err
	})
	if e == nil && dispatch != nil {
		e = q.execute(c, *dispatch)
	}
	stop := e == nil || errors.Is(e, fault.Denied) || attempt == 3
	result := "processed"
	if e != nil {
		result = "needs_review"
	}
	// Persist attempt evidence independently of a dropped request or expired lease.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(c), 5*time.Second)
	defer cancel()
	finishErr := a.db.Within(cleanup, func(tx context.Context) error {
		tag, err := a.db.Exec(tx, `UPDATE release_ai_repairs SET worker_done=$2 WHERE id=$1 AND worker_attempts=$3`, id, stop, attempt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return q.audit(tx, id, "automatic_attempt", map[string]string{"result": result})
	})
	return errors.Join(e, finishErr)
}

func (a *App) RunProjectAIRepairMaintenance(ctx context.Context) {
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if a.config.ProjectReleaseDisabled || a.maintenance.Load() {
			continue
		}
		for n := 0; n < 8 && ctx.Err() == nil && !a.maintenance.Load(); n++ {
			c, cancel := context.WithTimeout(ctx, 55*time.Second)
			err := a.processNextAIRepair(c)
			cancel()
			if errors.Is(err, pgx.ErrNoRows) {
				break
			}
			if err != nil && ctx.Err() == nil {
				slog.Debug("scoped release repair needs review")
				break
			}
		}
	}
}
