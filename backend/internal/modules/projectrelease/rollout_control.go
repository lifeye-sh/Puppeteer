package projectrelease

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
)

type RolloutBinding struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

// Called in the same transaction as the concrete run insertion, after its
// ordinary plan review, runner binding and asset authorization have passed.
func (s *Service) bindRolloutRun(ctx context.Context, actor, project, plan, unit, asset, run string, binding *RolloutBinding) error {
	var id, requiredPlan, state string
	var batch, current int
	var version int64
	var free, fresh bool
	err := s.db.Row(ctx, `SELECT t.rollout_id,t.plan_id,t.batch,r.state,r.batch,t.run_id IS NULL,COALESCE(r.gate_until>clock_timestamp(),false),r.version
        FROM release_rollout_targets t JOIN release_rollouts r ON r.id=t.rollout_id
        WHERE t.project_id=$1 AND t.unit_id=$2 AND t.asset_id=$3 AND t.reserved FOR UPDATE OF r,t`, project, unit, asset).Scan(&id, &requiredPlan, &batch, &state, &current, &free, &fresh, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		if binding != nil {
			return fault.Conflict
		}
		return nil
	}
	if err != nil {
		return err
	}
	if binding == nil || binding.ID != id || binding.Version != version || state != "active" || plan != requiredPlan || current != batch || !free || !fresh {
		return fault.Conflict
	}
	if err = s.rolloutPredecessors(ctx, id, batch, run); err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE release_rollout_targets SET run_id=$4 WHERE rollout_id=$1 AND unit_id=$2 AND asset_id=$3`, id, unit, asset, run)
	if err != nil {
		return err
	}
	return s.rolloutEvent(ctx, id, actor, "admitted", batch, map[string]string{"planId": plan, "runId": run, "assetId": asset})
}

// A previous wave may have been rolled back or quarantined between opening
// the gate, enqueueing a run, and claiming the concrete execution lease.
func (s *Service) rolloutPredecessors(ctx context.Context, id string, batch int, run string) error {
	if err := s.rolloutKnownCapacity(ctx, id, batch); err != nil {
		if errors.Is(err, ErrRolloutCapacity) {
			return fault.Conflict
		}
		return err
	}
	var stale bool
	if err := s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_rollout_targets t LEFT JOIN release_rollout_run_evidence e ON e.id=t.run_id WHERE t.rollout_id=$1 AND t.batch<$2 AND NOT COALESCE(e.installed AND (e.reservation IS NULL OR e.reservation=$3 OR EXISTS(SELECT 1 FROM release_rollout_targets sibling WHERE sibling.rollout_id=$1 AND sibling.batch=$2 AND sibling.run_id=e.reservation)),false))`, id, batch, run).Scan(&stale); err != nil {
		return err
	}
	if stale {
		return fault.Conflict
	}
	return nil
}

// Field confirmation may cover already-running installations outside the
// release center. Independently exclude targets the control plane knows are
// reserved, quarantined or left without an installed service.
func (s *Service) rolloutKnownCapacity(ctx context.Context, id string, batch int) error {
	var enough bool
	err := s.db.Row(ctx, `SELECT r.min_available=0 OR r.min_available<=(
		SELECT count(*) FROM release_rollout_targets t
		LEFT JOIN release_file_instances f USING(project_id,unit_id,asset_id)
		LEFT JOIN release_service_instances s USING(project_id,unit_id,asset_id)
		WHERE t.rollout_id=r.id AND t.batch<>$2
		AND t.unit_id=(SELECT unit_id FROM release_rollout_targets WHERE rollout_id=r.id AND batch=$2 LIMIT 1)
		AND NOT COALESCE(f.quarantined,false) AND NOT COALESCE(s.quarantined,false)
		AND NOT COALESCE(s.revision>0 AND s.current_artifact_sha256='',false)
		AND NOT EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=t.asset_id)
		AND NOT EXISTS(SELECT 1 FROM release_file_runs removed WHERE (removed.unit_id,removed.asset_id)=(t.unit_id,t.asset_id)
		  AND removed.state='failed' AND removed.reason='health_failed_removed' AND removed.receipt->>'revision'=f.revision::text))
		FROM release_rollouts r WHERE r.id=$1`, id, batch).Scan(&enough)
	if err != nil {
		return err
	}
	if !enough {
		return ErrRolloutCapacity
	}
	return nil
}

// Queued jobs may have been admitted before a human or automatic pause.
func (s *Service) allowRolloutStart(ctx context.Context, run string) error {
	var closed bool
	var id string
	var batch int
	err := s.db.Row(ctx, `SELECT r.id,t.batch,(NOT t.reserved OR r.state<>'active' OR r.batch<>t.batch OR r.gate_until IS NULL OR r.gate_until<=clock_timestamp())
		FROM release_rollout_targets t JOIN release_rollouts r ON r.id=t.rollout_id WHERE t.run_id=$1 FOR UPDATE OF r`, run).Scan(&id, &batch, &closed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if closed {
		return fault.Conflict
	}
	return s.rolloutPredecessors(ctx, id, batch, run)
}

func rolloutCapacity(d RolloutDetail, in RolloutAction, opening bool) error {
	size, total := 0, 0
	var unit string
	for _, t := range d.Targets {
		if t.Batch == d.Batch {
			size++
			unit = t.UnitID
		}
	}
	for _, t := range d.Targets {
		if t.UnitID == unit {
			total++
		}
	}
	if size == 0 || in.Healthy == nil || *in.Healthy < d.MinAvailable || *in.Healthy > total-size || !opening && !in.Serving {
		return ErrRolloutCapacity
	}
	if opening && d.TrafficMode == "external-drain" && (!in.Drained || in.Note == "") {
		return ErrRolloutCapacity
	}
	return nil
}

func (s *Service) ChangeRollout(ctx context.Context, actor, project, id, action string, in RolloutAction, auth RolloutAuthorize) (RolloutDetail, error) {
	var empty RolloutDetail
	in.Note = strings.TrimSpace(in.Note)
	if auth == nil || !ValidID(id) || in.Version < 1 || utf8.RuneCountInString(in.Note) > 500 {
		return empty, fault.Invalid
	}
	if _, err := s.access(ctx, actor, project, true); err != nil {
		return empty, err
	}
	// Lock before reading the run states; completion observers use this lock too.
	var locked string
	if err := s.db.Row(ctx, `SELECT id FROM release_rollouts WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id).Scan(&locked); err != nil {
		return empty, err
	}
	d, err := s.RolloutDetail(ctx, actor, project, id, auth)
	if err != nil {
		return empty, err
	}
	if err = s.AuthorizeEnvironment(ctx, actor, project, d.EnvironmentID, "deploy"); err != nil {
		return empty, err
	}
	if d.Version != in.Version || d.State == "succeeded" || d.State == "aborted" {
		return empty, fault.Conflict
	}
	next, reason, batch := d.State, "", d.Batch
	freshGate := false
	switch action {
	case "open", "resume":
		if action == "open" && d.State != "waiting" || action == "resume" && d.State != "paused" && d.State != "active" {
			return empty, fault.Conflict
		}
		if err = rolloutCapacity(d, in, true); err != nil {
			return empty, err
		}
		if err = s.rolloutKnownCapacity(ctx, id, batch); err != nil {
			return empty, err
		}
		// Revalidate the frozen configuration and receipt chain every time a
		// capacity/drain gate is opened. A resumed batch never replays successes.
		checked := map[string]bool{}
		for _, t := range d.Targets {
			if t.Batch < batch && !t.Verified {
				return empty, ErrRolloutReceipt
			}
			if t.Batch != batch {
				continue
			}
			if t.State == "unknown" || t.State == "succeeded" && !t.Verified {
				return empty, ErrRolloutReceipt
			}
			if !checked[t.PlanID] {
				p, e := s.ReleasePlan(ctx, actor, project, t.PlanID)
				if e != nil {
					return empty, e
				}
				if p.ConfigurationChanged {
					return empty, fault.Conflict
				}
				checked[t.PlanID] = true
			}
			if t.State == "failed" || t.State == "cancelled" {
				if in.Note == "" {
					return empty, ErrRolloutGate
				}
				if _, err = s.db.Exec(ctx, `UPDATE release_rollout_targets SET run_id=NULL WHERE rollout_id=$1 AND run_id=$2`, id, t.RunID); err != nil {
					return empty, err
				}
				if err = s.rolloutEvent(ctx, id, actor, "retry", batch, map[string]string{"priorRunId": t.RunID, "assetId": t.AssetID, "note": in.Note}); err != nil {
					return empty, err
				}
			}
		}
		next = "active"
		freshGate = true
	case "pause":
		if d.State != "active" && d.State != "waiting" {
			return empty, fault.Conflict
		}
		next = "paused"
		reason = "operator"
	case "advance":
		if d.State != "active" {
			return empty, fault.Conflict
		}
		if err = rolloutCapacity(d, in, false); err != nil {
			return empty, err
		}
		if err = s.rolloutKnownCapacity(ctx, id, batch); err != nil {
			return empty, err
		}
		more := false
		for _, t := range d.Targets {
			if t.Batch <= batch && !t.Verified {
				return empty, ErrRolloutReceipt
			}
			if t.Batch > batch {
				more = true
			}
		}
		if more {
			next = "waiting"
			batch++
		} else {
			next = "succeeded"
		}
	case "abort":
		if in.Note == "" {
			return empty, fault.Invalid
		}
		for _, t := range d.Targets {
			if t.State == "running" || t.State == "queued" {
				return empty, ErrRolloutGate
			}
		}
		next = "aborted"
		reason = "operator"
	default:
		return empty, fault.Invalid
	}
	if next == "succeeded" || next == "aborted" {
		if _, err = s.db.Exec(ctx, `UPDATE release_rollout_targets SET reserved=false WHERE rollout_id=$1`, id); err != nil {
			return empty, err
		}
	}
	if _, err = s.db.Exec(ctx, `UPDATE release_rollouts SET state=$2,batch=$3,version=version+1,reason=$4,gate_until=CASE WHEN $5 THEN clock_timestamp()+interval '15 minutes' END WHERE id=$1`, id, next, batch, reason, freshGate); err != nil {
		return empty, err
	}
	if err = s.rolloutEvent(ctx, id, actor, action, d.Batch, in); err != nil {
		return empty, err
	}
	return s.RolloutDetail(ctx, actor, project, id, auth)
}

// Safe restore default: operators must reconfirm drain and capacity after restore.
func (s *Service) PauseRestoredRollouts(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `WITH changed AS (UPDATE release_rollouts SET state='paused',reason='restored',gate_until=NULL,version=version+1 WHERE state IN ('active','waiting') RETURNING id,batch)
        INSERT INTO release_rollout_events(rollout_id,action,batch) SELECT id,'restore_pause',batch FROM changed`)
	return err
}
