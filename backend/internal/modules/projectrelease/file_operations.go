package projectrelease

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

type FileOperation struct {
	projectrunner.FileOperation
	CanReconcile bool   `json:"canReconcile"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	SourceID     string `json:"-"`
}

func (s *FileStore) fileOperation(ctx context.Context, project, id string) (FileOperation, error) {
	var op FileOperation
	e := s.db.Row(ctx, `SELECT id,actor_id,action,lease_epoch,started_at,deadline,state,reason,source_run_id FROM release_file_operations WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id).Scan(&op.ID, &op.ActorID, &op.Action, &op.LeaseEpoch, &op.IssuedAt, &op.Deadline, &op.State, &op.Reason, &op.SourceID)
	op.IssuedAt = op.IssuedAt.UTC()
	op.Deadline = op.Deadline.UTC()
	return op, e
}
func (s *FileStore) BeginFileOperation(ctx context.Context, actor, project, source string, in ServiceOperationInput, auth ReviewAuthorize, connected func(context.Context, FileRun) error) (FileOperation, bool, error) {
	var out FileOperation
	created := false
	if !ValidID(source) || !ValidID(in.IdempotencyKey) || (in.Action != "start" && in.Action != "stop" && in.Action != "restart") || connected == nil || auth == nil {
		return out, false, fault.Invalid
	}
	e := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, project, true); e != nil {
			return e
		}
		var existing string
		e := s.db.Row(c, `SELECT id FROM release_file_operations WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, project, actor, in.IdempotencyKey).Scan(&existing)
		if e == nil {
			out, e = s.fileOperation(c, project, existing)
			if e != nil {
				return e
			}
			if out.Action != in.Action || out.SourceID != source {
				return fault.Conflict
			}
			// A duplicate never authorizes a new effect, including after a newer deployment.
			_, e = s.fileHistoryAccess(c, actor, project, source, auth)
			return e
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		r, e := s.fileOperationSource(c, actor, project, source, "", auth)
		if e != nil {
			return e
		}
		if e = connected(c, r); e != nil {
			return e
		}
		var epoch int64
		e = s.db.Row(c, `UPDATE release_file_instances i SET lease_epoch=lease_epoch+1 WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND NOT quarantined AND operation_revision<128 AND revision=$4 AND lease_epoch<4611686018427387904 AND NOT EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id) RETURNING lease_epoch`, project, r.UnitID, r.AssetID, r.Request.ExpectedRevision+1).Scan(&epoch)
		if errors.Is(e, pgx.ErrNoRows) {
			return fault.Conflict
		}
		if e != nil {
			return e
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		out = FileOperation{FileOperation: projectrunner.FileOperation{ID: uuid.NewString(), ActorID: actor, Action: in.Action, LeaseEpoch: epoch, IssuedAt: now, Deadline: now.Add(2 * time.Minute)}, State: "running", SourceID: source}
		_, e = s.db.Exec(c, `INSERT INTO release_file_operations(id,source_run_id,project_id,unit_id,asset_id,actor_id,idempotency_key,action,lease_epoch,started_at,deadline) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, out.ID, r.ID, project, r.UnitID, r.AssetID, actor, in.IdempotencyKey, in.Action, epoch, now, out.Deadline)
		if e != nil {
			return e
		}
		created = true
		return s.audit(c, FileAudit{ProjectID: project, RunID: source, OperationID: out.ID, ActorID: actor, Action: "project.files.operation." + in.Action, ToState: "running"})
	})
	return out, created, e
}
func (s *FileStore) fileHistoryAccess(c context.Context, actor, project, source string, auth ReviewAuthorize) (FileRun, error) {
	r, e := s.reconcileAccess(c, actor, project, source, auth)
	if e != nil {
		return r, e
	}
	if r.Receipt == nil || r.Request.Compose == nil && r.Request.IIS == nil {
		return r, fault.Conflict
	}
	return r, nil
}
func (s *FileStore) fileOperationSource(c context.Context, actor, project, source, reservation string, auth ReviewAuthorize) (FileRun, error) {
	r, e := s.fileHistoryAccess(c, actor, project, source, auth)
	if e != nil {
		return r, e
	}
	if r.Receipt.Reason == "health_failed_removed" {
		return r, fault.Conflict
	}
	var current bool
	e = s.db.Row(c, `SELECT EXISTS(SELECT 1 FROM release_file_instances i WHERE i.project_id=$1 AND i.unit_id=$2 AND i.asset_id=$3 AND i.runner_id=$4 AND i.revision=$5 AND i.operation_revision<128 AND NOT i.quarantined AND EXISTS(SELECT 1 FROM release_unit_targets t WHERE t.project_id=i.project_id AND t.unit_id=i.unit_id AND t.asset_id=i.asset_id) AND NOT EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id AND a.run_id::text<>$6))`, project, r.UnitID, r.AssetID, r.Request.Binding.RunnerID, r.Receipt.Revision, reservation).Scan(&current)
	if e == nil && !current {
		e = fault.Conflict
	}
	return r, e
}
func (s *FileStore) WithFileOperation(ctx context.Context, actor, project, id string, resolve bool, auth ReviewAuthorize, fn func(context.Context, FileRun, FileOperation) error) error {
	if !ValidID(id) || auth == nil || fn == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, project, true); e != nil {
			return e
		}
		op, e := s.fileOperation(c, project, id)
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
		r, e := s.fileOperationSource(c, actor, project, op.SourceID, op.ID, auth)
		if e != nil {
			return e
		}
		var held bool
		e = s.db.Row(c, `SELECT EXISTS(SELECT 1 FROM release_asset_reservations a JOIN release_file_instances i ON a.asset_id=i.asset_id WHERE a.run_id=$1 AND a.kind='file-operation' AND i.project_id=$2 AND i.unit_id=$3 AND i.asset_id=$4 AND i.lease_epoch=$5)`, op.ID, project, r.UnitID, r.AssetID, op.LeaseEpoch).Scan(&held)
		if e != nil {
			return e
		}
		if !held {
			return fault.Conflict
		}
		return fn(c, r, op)
	})
}
func (s *FileStore) FinishFileOperation(ctx context.Context, actor string, r FileRun, op FileOperation, m projectrunner.FileOperationMessage, result projectrunner.FileOperationResult) error {
	now := time.Now().UTC()
	if !s.db.InTransaction(ctx) || m.Fresh(now) != nil || result.ObservedAt.After(now) || r.Request == nil || op.FileOperation != m.Operation || result.Validate(*r.Request, m.Operation) != nil {
		return fault.Conflict
	}
	sha, e := m.Source.Digest()
	if e != nil || sha != r.requestSHA {
		return fault.Conflict
	}
	data, e := json.Marshal(result)
	if e != nil {
		return e
	}
	tag, e := s.db.Exec(ctx, `UPDATE release_file_instances SET operation_revision=operation_revision+1,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND lease_epoch=$4 AND NOT quarantined`, r.ProjectID, r.UnitID, r.AssetID, op.LeaseEpoch)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return fault.Conflict
	}
	_, e = s.db.Exec(ctx, `UPDATE release_file_operations SET state=$2,reason=$3,result=$4 WHERE id=$1`, op.ID, result.State, result.Reason, data)
	if e != nil {
		return e
	}
	return s.audit(ctx, FileAudit{ProjectID: r.ProjectID, RunID: r.ID, OperationID: op.ID, ActorID: actor, Action: "project.files.operation.finished", FromState: op.State, ToState: result.State})
}
func (s *FileStore) FileOperations(ctx context.Context, actor, project, source string, auth ReviewAuthorize) ([]FileOperation, error) {
	if !ValidID(source) || auth == nil {
		return nil, fault.Invalid
	}
	if _, e := s.fileHistoryAccess(ctx, actor, project, source, auth); e != nil {
		return nil, e
	}
	rows, e := s.db.Rows(ctx, `SELECT id,actor_id,action,lease_epoch,started_at,deadline,state,reason FROM release_file_operations WHERE project_id=$1 AND source_run_id=$2 ORDER BY started_at DESC LIMIT 128`, project, source)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []FileOperation{}
	for rows.Next() {
		var op FileOperation
		if e = rows.Scan(&op.ID, &op.ActorID, &op.Action, &op.LeaseEpoch, &op.IssuedAt, &op.Deadline, &op.State, &op.Reason); e != nil {
			return nil, e
		}
		op.CanReconcile = (op.State == "running" || op.State == "unknown") && op.Reason != "restored_requires_review" && !time.Now().UTC().Before(op.Deadline)
		out = append(out, op)
	}
	return out, rows.Err()
}
func (s *FileStore) FileOperationLost(ctx context.Context, project, id string) error {
	return s.transaction(ctx, func(c context.Context) error {
		op, e := s.fileOperation(c, project, id)
		if e != nil {
			return e
		}
		if op.State != "running" {
			return nil
		}
		if _, e = s.db.Exec(c, `UPDATE release_file_operations SET state='unknown',reason='operation_unconfirmed' WHERE id=$1`, id); e != nil {
			return e
		}
		return s.audit(c, FileAudit{ProjectID: project, RunID: op.SourceID, OperationID: id, ActorID: op.ActorID, Action: "project.files.operation.unknown", FromState: "running", ToState: "unknown"})
	})
}

func (s *FileStore) ExpireFileOperations(ctx context.Context) error {
	return s.transaction(ctx, func(c context.Context) error {
		rows, e := s.db.Rows(c, `UPDATE release_file_operations SET state='unknown',reason='operation_unconfirmed' WHERE id IN (SELECT id FROM release_file_operations WHERE state='running' AND deadline<=$1::timestamptz ORDER BY deadline,id LIMIT 32 FOR UPDATE SKIP LOCKED) RETURNING id,project_id,source_run_id,actor_id`, time.Now().UTC())
		if e != nil {
			return e
		}
		var events []FileAudit
		for rows.Next() {
			ev := FileAudit{Action: "project.files.operation.unknown", FromState: "running", ToState: "unknown"}
			if e = rows.Scan(&ev.OperationID, &ev.ProjectID, &ev.RunID, &ev.ActorID); e != nil {
				rows.Close()
				return e
			}
			events = append(events, ev)
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return e
		}
		for _, ev := range events {
			if e = s.audit(c, ev); e != nil {
				return e
			}
		}
		return nil
	})
}

func (s *FileStore) CheckFileOperationTarget(c context.Context, actor string, r FileRun, target FileTarget) error {
	return s.fileStatusTarget(c, actor, r.ProjectID, r, target)
}

func (s *FileStore) CanOperateFile(c context.Context, actor, project, source string, auth ReviewAuthorize, connected func(FileRun) bool) bool {
	if !s.db.InTransaction(c) || auth == nil || connected == nil {
		return false
	}
	run, e := s.fileOperationSource(c, actor, project, source, "", auth)
	return e == nil && connected(run)
}
