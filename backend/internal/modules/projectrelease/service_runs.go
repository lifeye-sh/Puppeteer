package projectrelease

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/postgres"
	"puppeteer/backend/internal/platform/projectenvironment"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strings"
	"time"
)

const MaxServiceRuns = 1000

type ServiceAudit struct{ ActorID, ProjectID, RunID, OperationID, Action, FromState, ToState string }
type ServiceRunStore struct {
	db       *postgres.DB
	projects *Service
	audit    func(context.Context, ServiceAudit) error
}

func NewServiceRunStore(db *postgres.DB, audit func(context.Context, ServiceAudit) error) *ServiceRunStore {
	return &ServiceRunStore{db: db, projects: New(db), audit: audit}
}

type ServiceTarget struct {
	StateDirectorySupported bool
	RetentionSupported      bool
	RunnerID                string
	Scope                   projectservicejob.Scope
	Platform                projectrunner.Platform
	EnvironmentSupported    bool
}
type ServiceRunInput struct {
	Rollout        *RolloutBinding `json:"rollout,omitempty"`
	IdempotencyKey string          `json:"idempotencyKey"`
	SnapshotSHA256 string          `json:"snapshotSha256"`
	AssetID        string          `json:"assetId"`
	ReviewID       string          `json:"reviewId"`
}
type ServiceRun struct {
	Scope                                                                     projectservicejob.Scope
	ID, ProjectID, UnitID, AssetID, PlanID, ReviewID, ActorID, SnapshotSHA256 string
	State                                                                     projectrunner.State
	Reason                                                                    string
	CreatedAt, QueueUntil                                                     time.Time
	StartedAt, Deadline, EndedAt                                              *time.Time
	Request                                                                   *projectservicejob.Request
	Receipt                                                                   *projectservicejob.Receipt
	key, requestID, stepID, claimToken, requestSHA                            string
}
type ServiceDispatch struct {
	Request     projectservicejob.Request
	ClaimToken  string
	Artifact    []byte
	Environment []byte
}

const serviceRunColumns = `id,project_id,unit_id,asset_id,plan_id,coalesce(review_id::text,''),actor_id,snapshot_sha256,state,reason,created_at,queue_until,started_at,deadline,ended_at,idempotency_key,request_id,step_id,coalesce(claim_token::text,''),coalesce(request_sha256,''),request,receipt,scope`

func (s *ServiceRunStore) transaction(ctx context.Context, fn func(context.Context) error) error {
	if s.audit == nil || s.db.InTransaction(ctx) {
		return fault.Conflict
	}
	err := s.db.Within(ctx, fn)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "23503") {
		return fault.Conflict
	}
	return err
}
func (s *ServiceRunStore) load(ctx context.Context, projectID, id string) (ServiceRun, error) {
	var r ServiceRun
	var raw, receipt, scope []byte
	err := s.db.Row(ctx, `SELECT `+serviceRunColumns+` FROM release_service_runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, projectID, id).Scan(&r.ID, &r.ProjectID, &r.UnitID, &r.AssetID, &r.PlanID, &r.ReviewID, &r.ActorID, &r.SnapshotSHA256, &r.State, &r.Reason, &r.CreatedAt, &r.QueueUntil, &r.StartedAt, &r.Deadline, &r.EndedAt, &r.key, &r.requestID, &r.stepID, &r.claimToken, &r.requestSHA, &raw, &receipt, &scope)
	if err != nil {
		return r, err
	}
	if err := projectrunner.DecodeBounded(scope, &r.Scope); err != nil || r.Scope.Validate() != nil {
		return r, fault.Conflict
	}
	if len(raw) > 0 {
		var q projectservicejob.Request
		e := projectrunner.DecodeBounded(raw, &q)
		if e != nil {
			return r, e
		}
		digest, _ := q.Digest(r.Scope)
		b := q.Files.Binding
		if b.ProjectID != r.ProjectID || b.PlanID != r.PlanID || b.PlanSHA256 != r.SnapshotSHA256 || b.RunID != r.ID || b.ActorID != r.ActorID || b.TargetID != r.AssetID || b.RequestID != r.requestID || b.StepID != r.stepID || q.Files.UnitID != r.UnitID || digest != r.requestSHA || r.StartedAt == nil || r.Deadline == nil || !q.Files.IssuedAt.Equal(*r.StartedAt) || !q.Files.Deadline.Equal(*r.Deadline) {
			return r, fault.Conflict
		}
		r.Request = &q
		if len(receipt) > 0 {
			rc, e := projectservicejob.DecodeReceipt(receipt, r.Scope, q)
			if e != nil {
				return r, e
			}
			r.Receipt = &rc
		}
	}
	return r, nil
}
func (s *ServiceRunStore) event(ctx context.Context, r ServiceRun, actor, from, action string) error {
	if _, err := s.db.Exec(ctx, `INSERT INTO release_service_events(run_id,from_state,to_state,reason) VALUES($1,$2,$3,$4)`, r.ID, from, r.State, r.Reason); err != nil {
		return err
	}
	return s.audit(ctx, ServiceAudit{ActorID: actor, ProjectID: r.ProjectID, RunID: r.ID, Action: action, FromState: from, ToState: string(r.State)})
}
func servicePlan(plan ReleasePlanDetail, target ServiceTarget) error {
	if !target.RetentionSupported {
		return fault.Conflict
	}
	snap := plan.Snapshot
	if len(snap.Variables) > 0 && !target.EnvironmentSupported {
		return fault.Conflict
	}
	if plan.ConfigurationChanged || snap.Unit.Mode != "systemd" || snap.Unit.TargetOS != "linux" || snap.Runtime == nil || snap.Runtime.Deployment == nil || snap.Runtime.Deployment.Systemd == nil || ValidateRuntime(snap.Unit, snap.Runtime) != nil {
		return fault.Conflict
	}
	d := snap.Runtime.Deployment
	c := d.Systemd
	if c.EnvironmentOnly != target.Scope.EnvironmentOnly || c.EnvironmentOnly && (snap.Runtime.ReviewedTemplate == nil || len(snap.Variables) > 0) {
		return fault.Conflict
	}
	if c.PersistentData && !target.StateDirectorySupported {
		return fault.Conflict
	}
	scope := target.Scope
	if scope.Validate() != nil || scope.Owner.ProjectID != snap.ProjectID || scope.Owner.UnitID != plan.UnitID || scope.Owner.RunnerID != target.RunnerID || scope.PublicationParent != d.Directory || scope.Name != c.Name || scope.User != c.User || scope.Group != c.Group || target.Platform != (projectrunner.Platform{OS: snap.Unit.TargetOS, Architecture: snap.Unit.TargetArch}) {
		return fault.Conflict
	}
	return nil
}
func serviceRequest(files projectrunner.FileRequest, runtime *RuntimeConfig, scope projectservicejob.Scope) (projectservicejob.Request, error) {
	p := runtime.Process
	c := runtime.Deployment.Systemd
	h := runtime.Health
	q := projectservicejob.Request{Files: files, Enabled: c.Enabled, Spec: projectsystemd.Spec{CaptureLogs: true, Identity: projectsystemd.Identity{ProjectID: scope.Owner.ProjectID, UnitID: scope.Owner.UnitID, Name: c.Name}, Executable: p.Executable, Arguments: p.Arguments, WorkingDirectory: p.WorkingDirectory, User: c.User, Group: c.Group, Restart: c.Restart, StartTimeoutSeconds: p.StartTimeoutSeconds, StopTimeoutSeconds: p.StopTimeoutSeconds, MemoryMaxBytes: 512 << 20, TasksMax: 128, CPUQuotaPercent: 100}}
	q.Health.Kind = "none"
	q.Spec.PersistentData = c.PersistentData
	q.RetainVersions = runtime.Deployment.RetainVersions
	q.EnvironmentOnly = c.EnvironmentOnly
	if c.EnvironmentOnly {
		q.RetainVersions = 0
	}
	if h.Kind != "none" {
		q.Health = projectprocess.Health{Kind: h.Kind, Port: h.Port, Path: h.Path, TLS: h.TLS, ExpectedStatus: h.ExpectedStatus, Timeout: time.Duration(h.TimeoutSeconds) * time.Second, Interval: time.Duration(h.IntervalSeconds) * time.Second, Attempts: h.Attempts}
	}
	return q, q.Validate(scope)
}
func (s *ServiceRunStore) Create(ctx context.Context, actor, projectID, planID string, in ServiceRunInput, target ServiceTarget, authorize ReviewAuthorize) (ServiceRun, error) {
	var out ServiceRun
	if !ValidID(in.IdempotencyKey) || !ValidID(in.AssetID) || !ValidID(planID) || !artifactHash.MatchString(in.SnapshotSHA256) || in.ReviewID != "" && !ValidID(in.ReviewID) || authorize == nil {
		return out, fault.Invalid
	}
	if target.Scope.Owner.TargetID != strings.ToLower(in.AssetID) {
		return out, fault.Conflict
	}
	in.IdempotencyKey = strings.ToLower(in.IdempotencyKey)
	in.AssetID = strings.ToLower(in.AssetID)
	in.ReviewID = strings.ToLower(in.ReviewID)
	err := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, projectID, true); e != nil {
			return e
		}
		if e := s.projects.ValidatePlanReview(c, actor, projectID, planID, in.ReviewID, authorize); e != nil {
			return e
		}
		plan, e := s.projects.ReleasePlan(c, actor, projectID, planID)
		if e != nil {
			return e
		}
		if e = servicePlan(plan, target); e != nil {
			return e
		}
		if plan.SnapshotSHA256 != in.SnapshotSHA256 {
			return fault.Conflict
		}
		found := false
		for _, t := range plan.Snapshot.Targets {
			if t.AssetID == in.AssetID {
				found = true
			}
		}
		if !found {
			return fault.Invalid
		}
		var existing string
		e = s.db.Row(c, `SELECT id FROM release_service_runs WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, projectID, actor, in.IdempotencyKey).Scan(&existing)
		if e == nil {
			out, e = s.load(c, projectID, existing)
			if e != nil {
				return e
			}
			if out.PlanID != plan.ID || out.SnapshotSHA256 != in.SnapshotSHA256 || out.AssetID != in.AssetID || out.ReviewID != in.ReviewID || out.Scope != target.Scope {
				return fault.Conflict
			}
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		var count int
		if e = s.db.Row(c, `SELECT count(*) FROM release_service_runs WHERE project_id=$1`, projectID).Scan(&count); e != nil {
			return e
		}
		if count >= MaxServiceRuns {
			return fault.Conflict
		}
		scopeSHA, e := target.Scope.Digest()
		if e != nil {
			return e
		}
		if _, e = s.db.Exec(c, `INSERT INTO release_service_instances(project_id,unit_id,asset_id,runner_id,scope_sha256) VALUES($1,$2,$3,$4,$5) ON CONFLICT(unit_id,asset_id) DO NOTHING`, projectID, plan.UnitID, in.AssetID, target.RunnerID, scopeSHA); e != nil {
			return e
		}
		var runner string
		var storedScope string
		var quarantined bool
		if e = s.db.Row(c, `SELECT runner_id,quarantined,scope_sha256 FROM release_service_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 FOR UPDATE`, projectID, plan.UnitID, in.AssetID).Scan(&runner, &quarantined, &storedScope); e != nil {
			return e
		}
		if runner != target.RunnerID || quarantined || storedScope != scopeSHA {
			return fault.Conflict
		}
		scopeRaw, _ := json.Marshal(target.Scope)
		var id string
		if e = s.db.Row(c, `INSERT INTO release_service_runs(project_id,unit_id,asset_id,plan_id,review_id,actor_id,idempotency_key,snapshot_sha256,scope) VALUES($1,$2,$3,$4,NULLIF($5,'')::uuid,$6,$7,$8,$9) RETURNING id`, projectID, plan.UnitID, in.AssetID, planID, in.ReviewID, actor, in.IdempotencyKey, in.SnapshotSHA256, scopeRaw).Scan(&id); e != nil {
			return e
		}
		if e = s.projects.bindRolloutRun(c, actor, projectID, plan.ID, plan.UnitID, in.AssetID, id, in.Rollout); e != nil {
			return e
		}
		out, e = s.load(c, projectID, id)
		if e != nil {
			return e
		}
		return s.event(c, out, actor, "", "project.services.queued")
	})
	if err != nil {
		return ServiceRun{}, err
	}
	return out, nil
}
func (s *ServiceRunStore) Get(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) (ServiceRun, error) {
	var out ServiceRun
	if !ValidID(id) || authorize == nil {
		return out, fault.Invalid
	}
	err := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, projectID, false); e != nil {
			return e
		}
		var e error
		out, e = s.load(c, projectID, id)
		if e != nil {
			return e
		}
		return authorize(c, actor, out.AssetID)
	})
	if err != nil {
		return ServiceRun{}, err
	}
	return out, nil
}
func (s *ServiceRunStore) Begin(ctx context.Context, actor, projectID, id string, target ServiceTarget, authorize ReviewAuthorize, keys ...[]byte) (ServiceDispatch, error) {
	return s.prepareDispatch(ctx, actor, projectID, id, target, authorize, true, keys...)
}

// PreviewDispatch builds the same fixed input without consuming an execution
// epoch or changing queued state. It is used only for read-only preflight.
func (s *ServiceRunStore) PreviewDispatch(ctx context.Context, actor, projectID, id string, target ServiceTarget, authorize ReviewAuthorize, keys ...[]byte) (ServiceDispatch, error) {
	return s.prepareDispatch(ctx, actor, projectID, id, target, authorize, false, keys...)
}
func (s *ServiceRunStore) prepareDispatch(ctx context.Context, actor, projectID, id string, target ServiceTarget, authorize ReviewAuthorize, start bool, keys ...[]byte) (ServiceDispatch, error) {
	var out ServiceDispatch
	if !ValidID(id) || authorize == nil || len(keys) > 1 {
		return out, fault.Invalid
	}
	err := s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, projectID, true); e != nil {
			return e
		}
		r, e := s.load(c, projectID, id)
		if e != nil {
			return e
		}
		if r.ActorID != actor {
			return fault.Denied
		}
		if r.State != projectrunner.Queued || r.Scope != target.Scope {
			return fault.Conflict
		}
		if e = s.projects.allowRolloutStart(c, id); e != nil {
			return e
		}
		if e = s.projects.ValidatePlanReview(c, actor, projectID, r.PlanID, r.ReviewID, authorize); e != nil {
			return e
		}
		plan, e := s.projects.ReleasePlan(c, actor, projectID, r.PlanID)
		if e != nil {
			return e
		}
		if plan.SnapshotSHA256 != r.SnapshotSHA256 {
			return fault.Conflict
		}
		if e = servicePlan(plan, target); e != nil {
			return e
		}
		var queueLive bool
		if e = s.db.Row(c, `SELECT clock_timestamp() < $1::timestamptz`, r.QueueUntil).Scan(&queueLive); e != nil {
			return e
		}
		if !queueLive {
			return fault.Conflict
		}
		var runner string
		var revision, epoch int64
		var quarantine bool
		var scopeSHA string
		if e = s.db.Row(c, `SELECT runner_id,revision,lease_epoch,quarantined,scope_sha256 FROM release_service_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 FOR UPDATE`, projectID, r.UnitID, r.AssetID).Scan(&runner, &revision, &epoch, &quarantine, &scopeSHA); e != nil {
			return e
		}
		expectedScope, _ := target.Scope.Digest()
		if runner != target.RunnerID || quarantine || revision >= 128 || epoch >= 1<<62 || scopeSHA != expectedScope {
			return fault.Conflict
		}
		artifact, data, e := s.projects.ArtifactData(c, actor, projectID, plan.Snapshot.Artifact.ArtifactID)
		if e != nil {
			return e
		}
		if artifact.SHA256 != plan.Snapshot.Artifact.SHA256 {
			return fault.Conflict
		}
		if _, e = InspectArtifact(c, data); e != nil {
			return e
		}
		// Lease freshness is checked by the control plane and Agent. PostgreSQL timestamps round-trip at microsecond precision.
		now := time.Now().UTC().Truncate(time.Microsecond)
		files := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: r.requestID, ProjectID: r.ProjectID, PlanID: r.PlanID, PlanSHA256: r.SnapshotSHA256, RunID: r.ID, TargetID: r.AssetID, StepID: r.stepID, ActorID: actor, RunnerID: runner, LeaseEpoch: epoch + 1}, UnitID: r.UnitID, Operation: projectrunner.ApplyFiles, Platform: target.Platform, ArtifactSHA256: artifact.SHA256, ArtifactSize: artifact.Size, ExpectedRevision: revision, IssuedAt: now, Deadline: now.Add(10 * time.Minute)}
		q, e := serviceRequest(files, plan.Snapshot.Runtime, target.Scope)
		if e != nil {
			return e
		}
		if !start {
			q.Files.Deadline = now.Add(30 * time.Second)
		}
		var key []byte
		if len(keys) == 1 {
			key = keys[0]
		}
		environment, e := s.projects.deploymentEnvironment(c, plan.Snapshot, key)
		if e != nil {
			return e
		}
		transferred := false
		defer func() {
			if !transferred {
				clear(environment)
			}
		}()
		q.EnvironmentSize = int64(len(environment))
		q.EnvironmentSHA256, e = projectenvironment.Digest(q.Files.Binding.RequestID, environment)
		if e != nil {
			return e
		}
		digest, e := q.Digest(target.Scope)
		if e != nil {
			return e
		}
		if !start {
			out = ServiceDispatch{Request: q, Artifact: data}
			return nil
		}
		raw, _ := json.Marshal(q)
		token := uuid.NewString()
		if _, e = s.db.Exec(c, `UPDATE release_service_instances SET lease_epoch=$4,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3`, projectID, r.UnitID, r.AssetID, epoch+1); e != nil {
			return e
		}
		if _, e = s.db.Exec(c, `UPDATE release_service_runs SET state='running',claim_token=$3,request=$4,request_sha256=$5,started_at=$6,deadline=$7 WHERE project_id=$1 AND id=$2`, projectID, id, token, raw, digest, now, q.Files.Deadline); e != nil {
			return e
		}
		r.State = projectrunner.Running
		if e = s.event(c, r, actor, "queued", "project.services.dispatched"); e != nil {
			return e
		}
		out = ServiceDispatch{Request: q, ClaimToken: token, Artifact: data, Environment: environment}
		transferred = true
		return nil
	})
	if err != nil {
		clear(out.Environment)
		return ServiceDispatch{}, err
	}
	return out, nil
}
func (s *ServiceRunStore) Complete(ctx context.Context, actor, projectID, id, token string, raw []byte, authorize ReviewAuthorize) error {
	if !ValidID(id) || !ValidID(token) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, projectID, true); e != nil {
			return e
		}
		r, e := s.load(c, projectID, id)
		if e != nil {
			return e
		}
		if r.ActorID != actor || r.claimToken != token {
			return fault.Denied
		}
		if r.State != projectrunner.Running || r.Request == nil {
			return fault.Conflict
		}
		if e = s.projects.ValidatePlanReview(c, actor, projectID, r.PlanID, r.ReviewID, authorize); e != nil {
			return e
		}
		return s.finish(c, actor, r, raw, false)
	})
}

// Lost records dispatch uncertainty even after actor revocation. The opaque
// claim token is internal and never exposed by the browser API.
func (s *ServiceRunStore) Lost(ctx context.Context, projectID, id, token string) error {
	if !ValidID(projectID) || !ValidID(id) || !ValidID(token) {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, e := s.load(c, projectID, id)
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
		if _, e = s.db.Exec(c, `UPDATE release_service_runs SET state='unknown',reason='dispatch_result_unknown',ended_at=clock_timestamp() WHERE project_id=$1 AND id=$2`, projectID, id); e != nil {
			return e
		}
		r.State = projectrunner.Unknown
		r.Reason = "dispatch_result_unknown"
		return s.event(c, r, "", "running", "project.services.unknown")
	})
}
func (s *ServiceRunStore) Cancel(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		p, e := s.projects.access(c, actor, projectID, true)
		if e != nil {
			return e
		}
		r, e := s.load(c, projectID, id)
		if e != nil {
			return e
		}
		if actor != r.ActorID && p.AccessRole != "owner" {
			return fault.Denied
		}
		if e = authorize(c, actor, r.AssetID); e != nil {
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
		if _, e = s.db.Exec(c, `UPDATE release_service_runs SET state=$3,reason=$4,ended_at=clock_timestamp() WHERE project_id=$1 AND id=$2`, projectID, id, r.State, r.Reason); e != nil {
			return e
		}
		return s.event(c, r, actor, from, "project.services.cancelled")
	})
}
func (s *ServiceRunStore) Guard(ctx context.Context, actor, projectID, id, token string, authorize ReviewAuthorize) error {
	if !ValidID(id) || !ValidID(token) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, projectID, true); e != nil {
			return e
		}
		r, e := s.load(c, projectID, id)
		if e != nil {
			return e
		}
		if r.ActorID != actor || r.claimToken != token || r.State != projectrunner.Running {
			return fault.Denied
		}
		if r.Deadline == nil || !time.Now().Before(*r.Deadline) {
			return fault.Conflict
		}
		return s.projects.ValidatePlanReview(c, actor, projectID, r.PlanID, r.ReviewID, authorize)
	})
}

func (s *ServiceRunStore) finish(c context.Context, actor string, r ServiceRun, raw []byte, recovery bool) error {
	projectID, id, from := r.ProjectID, r.ID, string(r.State)
	receipt, e := projectservicejob.DecodeReceipt(raw, r.Scope, *r.Request)
	if e != nil {
		return e
	}
	now := time.Now().UTC()
	if !recovery && !now.Before(r.Request.Files.Deadline) || receipt.FinishedAt.After(now) {
		return fault.Conflict
	}
	var previous, previousDefinition string
	if e = s.db.Row(c, `SELECT current_artifact_sha256,definition_sha256 FROM release_service_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 FOR UPDATE`, projectID, r.UnitID, r.AssetID).Scan(&previous, &previousDefinition); e != nil {
		return e
	}
	if receipt.State == projectrunner.Failed && receipt.CurrentArtifactSHA256 != previous {
		return fault.Conflict
	}
	if receipt.Reason == "health_failed_rolled_back" && receipt.DefinitionSHA256 != previousDefinition {
		return fault.Conflict
	}
	canonical, _ := json.Marshal(receipt)
	tag, e := s.db.Exec(c, `UPDATE release_service_instances SET revision=$4,current_artifact_sha256=$8,definition_sha256=$9,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND revision=$5 AND lease_epoch=$6 AND runner_id=$7 AND NOT quarantined`, projectID, r.UnitID, r.AssetID, receipt.Revision, r.Request.Files.ExpectedRevision, r.Request.Files.Binding.LeaseEpoch, r.Request.Files.Binding.RunnerID, receipt.CurrentArtifactSHA256, receipt.DefinitionSHA256)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return fault.Conflict
	}
	if _, e = s.db.Exec(c, `UPDATE release_service_runs SET state=$5,reason=$6,receipt=$3,ended_at=$4 WHERE project_id=$1 AND id=$2`, projectID, id, canonical, now, receipt.State, receipt.Reason); e != nil {
		return e
	}
	action := "project.services." + string(receipt.State)
	if recovery {
		action = "project.services.reconciled"
	}
	r.State = receipt.State
	r.Reason = receipt.Reason
	return s.event(c, r, actor, from, action)
}
