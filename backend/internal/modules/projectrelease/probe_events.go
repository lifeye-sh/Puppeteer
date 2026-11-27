package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

// A single-attempt probe has at most queued -> running -> unknown -> reviewed.
// Any new transition must update this bound and the validator together.
const MaxProbeEvents = 4

// ProbeEvent is safe lifecycle metadata. Sequence is local to this run; never
// expose the database's global identity sequence or infer missing actors.
type ProbeEvent struct {
	Sequence  int                 `json:"sequence"`
	FromState projectrunner.State `json:"fromState"`
	ToState   projectrunner.State `json:"toState"`
	Reason    string              `json:"reason"`
	CreatedAt time.Time           `json:"createdAt"`
}

// Called only after Inspect acquires the project and run/step locks, so the
// events and current state are a consistent snapshot of committed mutations.
func (s *ProbeStore) probeEvents(ctx context.Context, run ProbeRun) ([]ProbeEvent, error) {
	rows, err := s.db.Rows(ctx, `SELECT from_state,to_state,reason,created_at FROM release_probe_events WHERE run_id=$1 ORDER BY id LIMIT $2`, run.ID, MaxProbeEvents+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ProbeEvent{}
	for rows.Next() {
		item := ProbeEvent{Sequence: len(items) + 1}
		if err = rows.Scan(&item.FromState, &item.ToState, &item.Reason, &item.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = validateProbeEvents(run, items); err != nil {
		return nil, err
	}
	return items, nil
}

func validateProbeEvents(run ProbeRun, items []ProbeEvent) error {
	if len(items) == 0 || len(items) > MaxProbeEvents {
		return fault.Conflict
	}
	var state projectrunner.State
	reason := ""
	reviewed := false
	for _, e := range items {
		if reviewed || e.FromState != state {
			return fault.Conflict
		}
		valid := false
		switch state {
		case "":
			valid = e.ToState == projectrunner.Queued && e.Reason == ""
		case projectrunner.Queued:
			valid = (e.ToState == projectrunner.Running && e.Reason == "") || (e.ToState == projectrunner.Cancelled && (e.Reason == "cancelled_before_dispatch" || e.Reason == "queue_expired" || e.Reason == "restored_requires_review"))
		case projectrunner.Running:
			valid = (e.ToState == projectrunner.Succeeded && e.Reason == "") || (e.ToState == projectrunner.Failed && (e.Reason == "probe_failed" || e.Reason == "permission_denied" || e.Reason == "unsupported")) || (e.ToState == projectrunner.Unknown && (e.Reason == "cancel_requested_after_dispatch" || e.Reason == "dispatch_result_unknown" || e.Reason == "restored_requires_review"))
		case projectrunner.Unknown:
			valid = e.ToState == projectrunner.Unknown && e.Reason == "reservation_released"
			reviewed = valid
		}
		if !valid {
			return fault.Conflict
		}
		state = e.ToState
		if !reviewed {
			reason = e.Reason
		}
	}
	if state != run.State || reason != run.Reason || reviewed != (run.ReconciledAt != nil) {
		return fault.Conflict
	}
	return nil
}
