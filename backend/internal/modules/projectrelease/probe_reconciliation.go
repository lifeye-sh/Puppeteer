package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"unicode"
	"unicode/utf8"
)

type ProbeReconciliationInput struct {
	SnapshotSHA256  string `json:"snapshotSha256"`
	Note            string `json:"note"`
	ConfirmReadOnly bool   `json:"confirmReadOnly"`
}

// ReconcileTx runs inside the caller's password/MFA security transaction. It
// releases a reservation only; unknown and its immutable request remain intact.
func (s *ProbeStore) ReconcileTx(ctx context.Context, actor, projectID, id string, in ProbeReconciliationInput, authorize ProbeAuthorize) error {
	if !s.db.InTransaction(ctx) || s.audit == nil {
		return fault.Conflict
	}
	in.Note = strings.TrimSpace(in.Note)
	if !ValidID(id) || !in.ConfirmReadOnly || authorize == nil || !utf8.ValidString(in.Note) || utf8.RuneCountInString(in.Note) < 1 || utf8.RuneCountInString(in.Note) > 1000 {
		return fault.Invalid
	}
	for _, r := range in.Note {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return fault.Invalid
		}
	}
	if _, err := s.projects.lock(ctx, actor, projectID); err != nil {
		return err
	} // archive permits cleanup
	r, err := s.load(ctx, projectID, id)
	if err != nil {
		return err
	}
	if err = authorize(ctx, actor, r.AssetID); err != nil {
		return err
	}
	if r.State != projectrunner.Unknown || r.SnapshotSHA256 != in.SnapshotSHA256 || r.Request == nil || r.Request.Operation != projectrunner.ProbeHost || r.Deadline == nil {
		return fault.Conflict
	}
	if r.ReconciledAt != nil {
		if r.ReconciledBy == actor && r.ReconciliationNote == in.Note {
			return nil
		}
		return fault.Conflict
	}
	now, err := s.now(ctx)
	if err != nil {
		return err
	}
	if now.Before(*r.Deadline) {
		return fault.Conflict
	}
	if _, err = s.db.Exec(ctx, `UPDATE release_probe_steps SET reconciled_at=$2,reconciled_by=$3,reconciliation_note=$4 WHERE id=$1`, r.StepID, now, actor, in.Note); err != nil {
		return err
	}
	// Only the new event gets this reason. Do not rewrite the original outcome.
	r.Reason = "reservation_released"
	return s.event(ctx, r, actor, projectrunner.Unknown, "project.probes.reconciled")
}
