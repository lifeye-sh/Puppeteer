package projectrelease

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"strings"
	"time"
)

type ServiceOperationInput struct {
	Action         string `json:"action"`
	IdempotencyKey string `json:"idempotencyKey"`
}
type ServiceOperation struct {
	ID, ProjectID, UnitID, AssetID, SourceRunID, ActorID, Action string
	State                                                        projectrunner.State
	Reason                                                       string
	CreatedAt, QueueUntil                                        time.Time
	StartedAt, Deadline, EndedAt                                 *time.Time
	Request                                                      *projectservicejob.OperationRequest
	Receipt                                                      *projectservicejob.OperationRecord
	key, requestID, stepID, claimToken, requestSHA               string
}
type ServiceOperationDispatch struct {
	Request    projectservicejob.OperationRequest
	ClaimToken string
	Source     ServiceRun
}

func (s *ServiceRunStore) loadOperation(ctx context.Context, project, id string) (ServiceOperation, error) {
	var r ServiceOperation
	var raw, receipt []byte
	e := s.db.Row(ctx, `SELECT id,project_id,unit_id,asset_id,source_run_id,actor_id,action,state,reason,created_at,queue_until,started_at,deadline,ended_at,idempotency_key,request_id,step_id,coalesce(claim_token::text,''),coalesce(request_sha256,''),request,receipt FROM release_service_operations WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id).Scan(&r.ID, &r.ProjectID, &r.UnitID, &r.AssetID, &r.SourceRunID, &r.ActorID, &r.Action, &r.State, &r.Reason, &r.CreatedAt, &r.QueueUntil, &r.StartedAt, &r.Deadline, &r.EndedAt, &r.key, &r.requestID, &r.stepID, &r.claimToken, &r.requestSHA, &raw, &receipt)
	if e != nil {
		return r, e
	}
	if len(raw) > 0 {
		source, e := s.load(ctx, project, r.SourceRunID)
		if e != nil {
			return r, e
		}
		var q projectservicejob.OperationRequest
		if e = projectrunner.DecodeBounded(raw, &q); e != nil {
			return r, e
		}
		digest, e := q.Digest(source.Scope)
		b := q.Binding
		if e != nil || digest != r.requestSHA || b.RunID != r.ID || b.RequestID != r.requestID || b.StepID != r.stepID || b.ProjectID != project || b.TargetID != r.AssetID || b.ActorID != r.ActorID || q.UnitID != r.UnitID || q.SourceRunID != source.ID || q.SourceSHA256 != source.requestSHA || q.Action != r.Action || r.StartedAt == nil || r.Deadline == nil || !q.IssuedAt.Equal(*r.StartedAt) || !q.Deadline.Equal(*r.Deadline) {
			return r, fault.Conflict
		}
		r.Request = &q
		if len(receipt) > 0 {
			var v projectservicejob.OperationRecord
			if projectrunner.DecodeBounded(receipt, &v) != nil || v.Validate(source.Scope, q) != nil || v.State != r.State {
				return r, fault.Conflict
			}
			r.Receipt = &v
		}
	}
	return r, nil
}
func (s *ServiceRunStore) operationEvent(ctx context.Context, r ServiceOperation, actor, from, action string) error {
	if _, e := s.db.Exec(ctx, `INSERT INTO release_service_operation_events(operation_id,from_state,to_state,reason) VALUES($1,$2,$3,$4)`, r.ID, from, r.State, r.Reason); e != nil {
		return e
	}
	return s.audit(ctx, ServiceAudit{ActorID: actor, ProjectID: r.ProjectID, RunID: r.SourceRunID, OperationID: r.ID, Action: "project.service-operations." + action, FromState: from, ToState: string(r.State)})
}

// Current deployment identity is checked independently of the caller's old
// deployment approval. Operate permission is evaluated against today's policy.
func (s *ServiceRunStore) operationSource(ctx context.Context, actor, project, sourceID, reservation string, authorize ReviewAuthorize) (ServiceRun, int64, int64, error) {
	source, e := s.reconcileAccess(ctx, actor, project, sourceID, authorize)
	if e != nil {
		return source, 0, 0, e
	}
	if source.Scope.EnvironmentOnly || source.Receipt == nil || source.Request == nil || source.Receipt.CurrentArtifactSHA256 == "" || source.State != projectrunner.Succeeded && source.State != projectrunner.Failed {
		return source, 0, 0, fault.Conflict
	}
	var revision, operation, epoch int64
	var runner, scope, definition, artifact, held string
	var quarantine bool
	e = s.db.Row(ctx, `SELECT i.revision,i.operation_revision,i.lease_epoch,i.runner_id,i.scope_sha256,i.definition_sha256,i.current_artifact_sha256,i.quarantined,coalesce(a.run_id::text,'') FROM release_service_instances i LEFT JOIN release_asset_reservations a ON a.asset_id=i.asset_id WHERE i.project_id=$1 AND i.unit_id=$2 AND i.asset_id=$3 FOR UPDATE OF i`, project, source.UnitID, source.AssetID).Scan(&revision, &operation, &epoch, &runner, &scope, &definition, &artifact, &quarantine, &held)
	digest, _ := source.Scope.Digest()
	if e != nil {
		return source, 0, 0, e
	}
	if quarantine || revision != source.Receipt.Revision || definition != source.Receipt.DefinitionSHA256 || artifact != source.Receipt.CurrentArtifactSHA256 || scope != digest || runner != source.Request.Files.Binding.RunnerID || held != "" && held != reservation {
		return source, 0, 0, fault.Conflict
	}
	return source, operation, epoch, nil
}
func (s *ServiceRunStore) CreateOperation(ctx context.Context, actor, project, sourceID string, in ServiceOperationInput, authorize ReviewAuthorize) (ServiceOperation, error) {
	var out ServiceOperation
	if !ValidID(sourceID) || !ValidID(in.IdempotencyKey) || authorize == nil || in.Action != "start" && in.Action != "stop" && in.Action != "restart" {
		return out, fault.Invalid
	}
	in.IdempotencyKey = strings.ToLower(in.IdempotencyKey)
	e := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, project, true); e != nil {
			return e
		}
		var existing string
		e := s.db.Row(c, `SELECT id FROM release_service_operations WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, project, actor, in.IdempotencyKey).Scan(&existing)
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		source, revision, _, e := s.operationSource(c, actor, project, sourceID, existing, authorize)
		if e != nil {
			return e
		}
		if existing != "" {
			out, e = s.loadOperation(c, project, existing)
			if e != nil {
				return e
			}
			if out.SourceRunID != sourceID || out.Action != in.Action {
				return fault.Conflict
			}
			return nil
		}
		if revision >= projectservicejob.MaxOperations {
			return fault.Conflict
		}
		var count int
		if e = s.db.Row(c, `SELECT count(*) FROM release_service_operations WHERE project_id=$1`, project).Scan(&count); e != nil {
			return e
		}
		if count >= MaxServiceRuns {
			return fault.Conflict
		}
		var id string
		if e = s.db.Row(c, `INSERT INTO release_service_operations(project_id,unit_id,asset_id,source_run_id,actor_id,action,idempotency_key) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`, project, source.UnitID, source.AssetID, sourceID, actor, in.Action, in.IdempotencyKey).Scan(&id); e != nil {
			return e
		}
		out, e = s.loadOperation(c, project, id)
		if e != nil {
			return e
		}
		return s.operationEvent(c, out, actor, "", "queued")
	})
	if e != nil {
		return ServiceOperation{}, e
	}
	return out, nil
}
func (s *ServiceRunStore) BeginOperation(ctx context.Context, actor, project, id string, target ServiceTarget, authorize ReviewAuthorize) (ServiceOperationDispatch, error) {
	var out ServiceOperationDispatch
	if !ValidID(id) || authorize == nil {
		return out, fault.Invalid
	}
	e := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, project, true); e != nil {
			return e
		}
		r, e := s.loadOperation(c, project, id)
		if e != nil {
			return e
		}
		if r.ActorID != actor {
			return fault.Denied
		}
		if r.State != projectrunner.Queued {
			return fault.Conflict
		}
		if e = s.operationReservation(c, r); e != nil {
			return e
		}
		source, revision, epoch, e := s.operationSource(c, actor, project, r.SourceRunID, r.ID, authorize)
		if e != nil {
			return e
		}
		if source.Scope != target.Scope || source.Request.Files.Platform != target.Platform || source.Scope.Owner.RunnerID != target.RunnerID || revision >= projectservicejob.MaxOperations || epoch >= 1<<62 {
			return fault.Conflict
		}
		var queueLive bool
		if e = s.db.Row(c, `SELECT clock_timestamp() < $1::timestamptz`, r.QueueUntil).Scan(&queueLive); e != nil {
			return e
		}
		if !queueLive {
			return fault.Conflict
		}
		b := source.Request.Files.Binding
		b.Protocol = projectservicejob.OperationStream
		b.RequestID = r.requestID
		b.RunID = r.ID
		b.StepID = r.stepID
		b.ActorID = actor
		b.LeaseEpoch = epoch + 1
		// Lease freshness is checked by the control plane and Agent. PostgreSQL timestamps round-trip at microsecond precision.
		now := time.Now().UTC().Truncate(time.Microsecond)
		q := projectservicejob.OperationRequest{Binding: b, UnitID: r.UnitID, Platform: target.Platform, Action: r.Action, SourceRunID: source.ID, SourceSHA256: source.requestSHA, SourceRevision: source.Receipt.Revision, DefinitionSHA256: source.Receipt.DefinitionSHA256, ExpectedRevision: revision, IssuedAt: now, Deadline: now.Add(5 * time.Minute)}
		digest, e := q.Digest(target.Scope)
		if e != nil {
			return e
		}
		raw, _ := json.Marshal(q)
		token := uuid.NewString()
		if _, e = s.db.Exec(c, `UPDATE release_service_instances SET lease_epoch=$4,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3`, project, r.UnitID, r.AssetID, epoch+1); e != nil {
			return e
		}
		if _, e = s.db.Exec(c, `UPDATE release_service_operations SET state='running',claim_token=$3,request=$4,request_sha256=$5,started_at=$6,deadline=$7 WHERE project_id=$1 AND id=$2`, project, id, token, raw, digest, now, q.Deadline); e != nil {
			return e
		}
		r.State = projectrunner.Running
		if e = s.operationEvent(c, r, actor, "queued", "dispatched"); e != nil {
			return e
		}
		out = ServiceOperationDispatch{Request: q, ClaimToken: token, Source: source}
		return nil
	})
	if e != nil {
		return ServiceOperationDispatch{}, e
	}
	return out, nil
}
