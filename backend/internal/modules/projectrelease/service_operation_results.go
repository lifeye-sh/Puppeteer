package projectrelease

import (
	"bytes"
	"context"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

func (s *ServiceRunStore) operationReservation(ctx context.Context, r ServiceOperation) error {
	var held bool
	if e := s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_asset_reservations WHERE asset_id=$1 AND run_id=$2 AND kind='systemd-operation')`, r.AssetID, r.ID).Scan(&held); e != nil {
		return e
	}
	if !held {
		return fault.Conflict
	}
	return nil
}
func (s *ServiceRunStore) GetOperation(ctx context.Context, actor, project, id string, authorize ReviewAuthorize) (ServiceOperation, ServiceRun, error) {
	var out ServiceOperation
	var source ServiceRun
	if !ValidID(id) || authorize == nil {
		return out, source, fault.Invalid
	}
	e := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, project, true); e != nil {
			return e
		}
		var e error
		out, e = s.loadOperation(c, project, id)
		if e != nil {
			return e
		}
		source, e = s.reconcileAccess(c, actor, project, out.SourceRunID, authorize)
		return e
	})
	if e != nil {
		return ServiceOperation{}, ServiceRun{}, e
	}
	return out, source, nil
}
func (s *ServiceRunStore) GuardOperation(ctx context.Context, actor, project, id, token string, target ServiceTarget, authorize ReviewAuthorize) error {
	if !ValidID(id) || !ValidID(token) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, project, true); e != nil {
			return e
		}
		r, e := s.loadOperation(c, project, id)
		if e != nil {
			return e
		}
		if r.ActorID != actor || r.claimToken != token {
			return fault.Denied
		}
		if r.State != projectrunner.Running || r.Request == nil || r.Deadline == nil || !time.Now().Before(*r.Deadline) {
			return fault.Conflict
		}
		source, revision, epoch, e := s.operationSource(c, actor, project, r.SourceRunID, r.ID, authorize)
		if e != nil {
			return e
		}
		if source.Scope != target.Scope || source.Scope.Owner.RunnerID != target.RunnerID || source.Request.Files.Platform != target.Platform || revision != r.Request.ExpectedRevision || epoch != r.Request.Binding.LeaseEpoch {
			return fault.Conflict
		}
		return s.operationReservation(c, r)
	})
}
func (s *ServiceRunStore) LostOperation(ctx context.Context, project, id, token string) error {
	if !ValidID(project) || !ValidID(id) || !ValidID(token) {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, e := s.loadOperation(c, project, id)
		if e != nil {
			return e
		}
		if r.claimToken != token {
			return fault.Denied
		}
		if r.State == projectrunner.Unknown {
			return nil
		}
		if r.State != projectrunner.Running {
			return fault.Conflict
		}
		if _, e = s.db.Exec(c, `UPDATE release_service_operations SET state='unknown',reason='dispatch_result_unknown',ended_at=clock_timestamp() WHERE id=$1`, id); e != nil {
			return e
		}
		r.State = projectrunner.Unknown
		r.Reason = "dispatch_result_unknown"
		return s.operationEvent(c, r, "", "running", "unknown")
	})
}
func (s *ServiceRunStore) CancelOperation(ctx context.Context, actor, project, id string, authorize ReviewAuthorize) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		p, e := s.projects.access(c, actor, project, true)
		if e != nil {
			return e
		}
		r, e := s.loadOperation(c, project, id)
		if e != nil {
			return e
		}
		if r.ActorID != actor && p.AccessRole != "owner" {
			return fault.Denied
		}
		if _, e = s.reconcileAccess(c, actor, project, r.SourceRunID, authorize); e != nil {
			return e
		}
		from := string(r.State)
		switch r.State {
		case projectrunner.Queued:
			r.State = projectrunner.Cancelled
			r.Reason = "cancelled_before_dispatch"
		case projectrunner.Running:
			r.State = projectrunner.Unknown
			r.Reason = "cancel_requested_after_dispatch"
		default:
			return fault.Conflict
		}
		if _, e = s.db.Exec(c, `UPDATE release_service_operations SET state=$2,reason=$3,ended_at=clock_timestamp() WHERE id=$1`, id, r.State, r.Reason); e != nil {
			return e
		}
		return s.operationEvent(c, r, actor, from, "cancelled")
	})
}
func (s *ServiceRunStore) CompleteOperation(ctx context.Context, actor, project, id, token string, raw []byte, authorize ReviewAuthorize) error {
	return s.completeOperation(ctx, actor, project, id, token, raw, authorize, false)
}
func (s *ServiceRunStore) ConfirmOperation(ctx context.Context, actor, project, id string, raw []byte, authorize ReviewAuthorize) error {
	return s.completeOperation(ctx, actor, project, id, "", raw, authorize, true)
}
func (s *ServiceRunStore) completeOperation(ctx context.Context, actor, project, id, token string, raw []byte, authorize ReviewAuthorize, recovery bool) error {
	if !ValidID(id) || authorize == nil || !recovery && !ValidID(token) {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, project, true); e != nil {
			return e
		}
		r, e := s.loadOperation(c, project, id)
		if e != nil {
			return e
		}
		if r.Request == nil {
			return fault.Conflict
		}
		source, e := s.reconcileAccess(c, actor, project, r.SourceRunID, authorize)
		if e != nil {
			return e
		}
		var receipt projectservicejob.OperationRecord
		if projectrunner.DecodeBounded(raw, &receipt) != nil || receipt.Validate(source.Scope, *r.Request) != nil || receipt.State != projectrunner.Succeeded && receipt.State != projectrunner.Failed {
			return fault.Invalid
		}
		if receipt.ResolvedAt != nil && !recovery {
			return fault.Invalid
		}
		canonical, _ := json.Marshal(receipt)
		if recovery && (r.State == projectrunner.Succeeded || r.State == projectrunner.Failed) {
			old, _ := json.Marshal(r.Receipt)
			if !bytes.Equal(old, canonical) {
				return fault.Conflict
			}
			return nil
		}
		if recovery {
			if r.State != projectrunner.Unknown {
				return fault.Conflict
			}
		} else if r.ActorID != actor || r.claimToken != token || r.State != projectrunner.Running {
			return fault.Denied
		}
		now := time.Now().UTC()
		if receipt.FinishedAt == nil || receipt.FinishedAt.After(now) || !recovery && !now.Before(r.Request.Deadline) {
			return fault.Conflict
		}
		_, revision, epoch, e := s.operationSource(c, actor, project, r.SourceRunID, r.ID, authorize)
		if e != nil {
			return e
		}
		if e = s.operationReservation(c, r); e != nil {
			return e
		}
		if revision != r.Request.ExpectedRevision || epoch != r.Request.Binding.LeaseEpoch {
			return fault.Conflict
		}
		tag, e := s.db.Exec(c, `UPDATE release_service_instances SET operation_revision=$4,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND operation_revision=$5 AND lease_epoch=$6 AND NOT quarantined`, project, r.UnitID, r.AssetID, receipt.Revision, revision, epoch)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return fault.Conflict
		}
		if _, e = s.db.Exec(c, `UPDATE release_service_operations SET state=$2,reason=$3,receipt=$4,ended_at=$5 WHERE id=$1`, id, receipt.State, receipt.Reason, canonical, now); e != nil {
			return e
		}
		from := string(r.State)
		r.State = receipt.State
		r.Reason = receipt.Reason
		action := string(receipt.State)
		if recovery {
			action = "reconciled"
			if receipt.ResolvedAt != nil {
				action = "interruption_resolved"
			}
		}
		return s.operationEvent(c, r, actor, from, action)
	})
}
