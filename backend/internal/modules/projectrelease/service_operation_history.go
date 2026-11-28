package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

func (s *ServiceRunStore) OperationHistory(ctx context.Context, actor, project, sourceID string, page int, authorize ReviewAuthorize) ([]ServiceOperation, int, error) {
	out := []ServiceOperation{}
	total := 0
	if page < 1 || page > 40 || !ValidID(sourceID) || authorize == nil {
		return out, 0, fault.Invalid
	}
	err := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.reconcileAccess(c, actor, project, sourceID, authorize); e != nil {
			return e
		}
		if e := s.db.Row(c, `SELECT count(*) FROM release_service_operations WHERE project_id=$1 AND source_run_id=$2`, project, sourceID).Scan(&total); e != nil {
			return e
		}
		rows, e := s.db.Rows(c, `SELECT id FROM release_service_operations WHERE project_id=$1 AND source_run_id=$2 ORDER BY created_at DESC,id DESC LIMIT 25 OFFSET $3`, project, sourceID, (page-1)*25)
		if e != nil {
			return e
		}
		ids := []string{}
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return e
			}
			ids = append(ids, id)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		for _, id := range ids {
			v, e := s.loadOperation(c, project, id)
			if e != nil {
				return e
			}
			out = append(out, v)
		}
		return nil
	})
	return out, total, err
}

func (s *ServiceRunStore) CheckOperationRecovery(ctx context.Context, actor, project, id string, target ServiceTarget, authorize ReviewAuthorize) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, e := s.loadOperation(c, project, id)
		if e != nil {
			return e
		}
		if r.State != projectrunner.Unknown || r.Request == nil {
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
func (s *ServiceRunStore) expireOperation(ctx context.Context, r ServiceOperation, restore bool) error {
	from := string(r.State)
	switch r.State {
	case projectrunner.Queued:
		r.State = projectrunner.Cancelled
		r.Reason = "queue_expired"
	case projectrunner.Running:
		r.State = projectrunner.Unknown
		r.Reason = "dispatch_result_unknown"
	default:
		return nil
	}
	if restore {
		r.Reason = "restored_requires_review"
	}
	if _, e := s.db.Exec(ctx, `UPDATE release_service_operations SET state=$3,reason=$4,ended_at=clock_timestamp() WHERE project_id=$1 AND id=$2`, r.ProjectID, r.ID, r.State, r.Reason); e != nil {
		return e
	}
	return s.operationEvent(ctx, r, "", from, "expired")
}
func (s *ServiceRunStore) quarantineOperations(ctx context.Context) error {
	if !s.db.InTransaction(ctx) || s.audit == nil {
		return fault.Conflict
	}
	rows, e := s.db.Rows(ctx, `SELECT project_id,id FROM release_service_operations WHERE state IN ('queued','running') ORDER BY id`)
	if e != nil {
		return e
	}
	keys := []ServiceExpiryCursor{}
	for rows.Next() {
		var key ServiceExpiryCursor
		if e = rows.Scan(&key.ProjectID, &key.RunID); e != nil {
			rows.Close()
			return e
		}
		keys = append(keys, key)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, key := range keys {
		r, e := s.loadOperation(ctx, key.ProjectID, key.RunID)
		if e != nil {
			return e
		}
		if e = s.expireOperation(ctx, r, true); e != nil {
			return e
		}
	}
	return nil
}
