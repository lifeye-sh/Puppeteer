package projectrelease

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	job "puppeteer/backend/internal/platform/projectwindowsjob"
)

type WindowsOperation struct {
	job.Operation
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	SourceID string `json:"-"`
}

func (s *ServiceRunStore) windowsOperation(ctx context.Context, project, id string) (WindowsOperation, error) {
	var op WindowsOperation
	e := s.db.Row(ctx, `SELECT id,actor_id,action,lease_epoch,started_at,deadline,state,reason,source_run_id FROM release_windows_operations WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id).Scan(&op.ID, &op.ActorID, &op.Action, &op.LeaseEpoch, &op.IssuedAt, &op.Deadline, &op.State, &op.Reason, &op.SourceID)
	op.IssuedAt = op.IssuedAt.UTC()
	op.Deadline = op.Deadline.UTC()
	return op, e
}
func (s *ServiceRunStore) BeginWindowsOperation(ctx context.Context, actor, project, source string, in ServiceOperationInput, auth ReviewAuthorize, connected func(context.Context, WindowsRun) error) (WindowsOperation, bool, error) {
	var out WindowsOperation
	created := false
	if !ValidID(source) || !ValidID(in.IdempotencyKey) || (in.Action != "start" && in.Action != "stop" && in.Action != "restart") || connected == nil || auth == nil {
		return out, false, fault.Invalid
	}
	e := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, project, true); e != nil {
			return e
		}
		var existing string
		e := s.db.Row(c, `SELECT id FROM release_windows_operations WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, project, actor, in.IdempotencyKey).Scan(&existing)
		if e == nil {
			out, e = s.windowsOperation(c, project, existing)
			if e != nil {
				return e
			}
			if out.Action != in.Action || out.SourceID != source {
				return fault.Conflict
			}
			// A duplicate never authorizes a new effect, including after a newer deployment.
			_, e = s.windowsHistoryAccess(c, actor, project, source, auth)
			return e
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		r, e := s.windowsOperationSource(c, actor, project, source, "", auth)
		if e != nil {
			return e
		}
		if e = connected(c, r); e != nil {
			return e
		}
		var epoch int64
		e = s.db.Row(c, `UPDATE release_service_instances i SET lease_epoch=lease_epoch+1 WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND NOT quarantined AND current_artifact_sha256 IS NOT NULL AND current_artifact_sha256<>'' AND operation_revision<128 AND revision=$4 AND lease_epoch<4611686018427387904 AND NOT EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id) RETURNING lease_epoch`, project, r.UnitID, r.AssetID, r.Preparation.Files.ExpectedRevision+1).Scan(&epoch)
		if errors.Is(e, pgx.ErrNoRows) {
			return fault.Conflict
		}
		if e != nil {
			return e
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		out = WindowsOperation{Operation: job.Operation{ID: uuid.NewString(), ActorID: actor, Action: in.Action, LeaseEpoch: epoch, IssuedAt: now, Deadline: now.Add(2 * time.Minute)}, State: "running", SourceID: source}
		_, e = s.db.Exec(c, `INSERT INTO release_windows_operations(id,source_run_id,project_id,unit_id,asset_id,actor_id,idempotency_key,action,lease_epoch,started_at,deadline) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, out.ID, r.ID, project, r.UnitID, r.AssetID, actor, in.IdempotencyKey, in.Action, epoch, now, out.Deadline)
		if e != nil {
			return e
		}
		created = true
		return s.audit(c, ServiceAudit{ProjectID: project, RunID: source, OperationID: out.ID, ActorID: actor, Action: "project.windows.operation." + in.Action, ToState: "running"})
	})
	return out, created, e
}
func (s *ServiceRunStore) windowsHistoryAccess(c context.Context, actor, project, source string, auth ReviewAuthorize) (WindowsRun, error) {
	var r WindowsRun
	if _, e := s.projects.access(c, actor, project, true); e != nil {
		return r, e
	}
	r, e := s.loadWindows(c, project, source)
	if e != nil {
		return r, e
	}
	if r.Scope.EnvironmentOnly() {
		return r, fault.Conflict
	}
	env, e := s.dbEnv(c, project, r.UnitID)
	if e != nil {
		return r, e
	}
	if e = s.projects.AuthorizeEnvironment(c, actor, project, env.ID, "operate"); e != nil {
		return r, e
	}
	return r, auth(c, actor, r.AssetID)
}
func (s *ServiceRunStore) WithWindowsOperation(ctx context.Context, actor, project, id string, resolve bool, auth ReviewAuthorize, fn func(context.Context, WindowsRun, WindowsOperation) error) error {
	if !ValidID(id) || auth == nil || fn == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		op, e := s.windowsOperation(c, project, id)
		if e != nil {
			return e
		}
		if op.State != "running" && op.State != "unknown" || op.Reason == "restored_requires_review" {
			return fault.Conflict
		}
		if resolve {
			if time.Now().UTC().Before(op.Deadline) {
				return fault.Conflict
			}
		} else if op.ActorID != actor || op.State != "running" || !time.Now().UTC().Before(op.Deadline) {
			return fault.Denied
		}
		r, e := s.windowsOperationSource(c, actor, project, op.SourceID, op.ID, auth)
		if e != nil {
			return e
		}
		var held bool
		e = s.db.Row(c, `SELECT EXISTS(SELECT 1 FROM release_asset_reservations a JOIN release_service_instances i ON a.asset_id=i.asset_id WHERE a.run_id=$1 AND a.kind='windows-operation' AND i.project_id=$2 AND i.unit_id=$3 AND i.asset_id=$4 AND i.lease_epoch=$5)`, op.ID, project, r.UnitID, r.AssetID, op.LeaseEpoch).Scan(&held)
		if e != nil {
			return e
		}
		if !held {
			return fault.Conflict
		}
		return fn(c, r, op)
	})
}
func (s *ServiceRunStore) FinishWindowsOperation(ctx context.Context, actor string, r WindowsRun, op WindowsOperation, m job.ExecutionMessage, raw []byte) error {
	if !s.db.InTransaction(ctx) || m.Operation == nil || op.Operation != *m.Operation || r.Prepared == nil || *r.Prepared != m.Request {
		return fault.Conflict
	}
	receipt, e := job.DecodeExecutionReceipt(raw, r.Scope, m)
	if e != nil {
		return e
	}
	result := receipt.Operation
	if result == nil {
		return fault.Conflict
	}
	data, e := json.Marshal(result)
	if e != nil {
		return e
	}
	tag, e := s.db.Exec(ctx, `UPDATE release_service_instances SET operation_revision=operation_revision+1,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND lease_epoch=$4 AND NOT quarantined`, r.ProjectID, r.UnitID, r.AssetID, op.LeaseEpoch)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return fault.Conflict
	}
	_, e = s.db.Exec(ctx, `UPDATE release_windows_operations SET state=$2,reason=$3,result=$4 WHERE id=$1`, op.ID, result.State, result.Reason, data)
	if e != nil {
		return e
	}
	return s.audit(ctx, ServiceAudit{ProjectID: r.ProjectID, RunID: r.ID, OperationID: op.ID, ActorID: actor, Action: "project.windows.operation.finished", FromState: op.State, ToState: result.State})
}
func (s *ServiceRunStore) WindowsOperations(ctx context.Context, actor, project, source string, auth ReviewAuthorize) ([]WindowsOperation, error) {
	if !ValidID(source) || auth == nil {
		return nil, fault.Invalid
	}
	if _, e := s.windowsHistoryAccess(ctx, actor, project, source, auth); e != nil {
		return nil, e
	}
	rows, e := s.db.Rows(ctx, `SELECT id,actor_id,action,lease_epoch,started_at,deadline,state,reason FROM release_windows_operations WHERE project_id=$1 AND source_run_id=$2 ORDER BY started_at DESC LIMIT 128`, project, source)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []WindowsOperation{}
	for rows.Next() {
		var op WindowsOperation
		if e = rows.Scan(&op.ID, &op.ActorID, &op.Action, &op.LeaseEpoch, &op.IssuedAt, &op.Deadline, &op.State, &op.Reason); e != nil {
			return nil, e
		}
		out = append(out, op)
	}
	return out, rows.Err()
}
func (s *ServiceRunStore) WindowsOperationLost(ctx context.Context, project, id string) error {
	return s.transaction(ctx, func(c context.Context) error {
		op, e := s.windowsOperation(c, project, id)
		if e != nil {
			return e
		}
		if op.State != "running" {
			return nil
		}
		if _, e = s.db.Exec(c, `UPDATE release_windows_operations SET state='unknown',reason='operation_unconfirmed' WHERE id=$1`, id); e != nil {
			return e
		}
		return s.audit(c, ServiceAudit{ProjectID: project, RunID: op.SourceID, OperationID: id, ActorID: op.ActorID, Action: "project.windows.operation.unknown", FromState: "running", ToState: "unknown"})
	})
}
