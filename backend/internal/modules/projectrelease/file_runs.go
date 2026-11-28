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
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"time"
)

const MaxFileRuns = 1000

type FileAudit struct{ ActorID, ProjectID, RunID, OperationID, Action, FromState, ToState string }
type FileStore struct {
	db       *postgres.DB
	projects *Service
	audit    func(context.Context, FileAudit) error
}

func NewFileStore(db *postgres.DB, audit func(context.Context, FileAudit) error) *FileStore {
	return &FileStore{db: db, projects: New(db), audit: audit}
}

type FileTarget struct {
	IISScopeSHA256            string
	Retention                 bool
	Compose                   bool
	RunnerID, DirectorySHA256 string
	Platform                  projectrunner.Platform
}
type FileRunInput struct {
	Rollout        *RolloutBinding `json:"rollout,omitempty"`
	IdempotencyKey string          `json:"idempotencyKey"`
	SnapshotSHA256 string          `json:"snapshotSha256"`
	AssetID        string          `json:"assetId"`
	ReviewID       string          `json:"reviewId"`
}
type FileRun struct {
	ID, ProjectID, UnitID, AssetID, PlanID, ReviewID, ActorID, SnapshotSHA256 string
	State                                                                     projectrunner.State
	Reason                                                                    string
	CreatedAt, QueueUntil                                                     time.Time
	StartedAt, Deadline, EndedAt                                              *time.Time
	Request                                                                   *projectrunner.FileRequest
	Receipt                                                                   *projectrunner.FileReceipt
	key, requestID, stepID, claimToken, requestSHA                            string
}
type FileDispatch struct {
	Request    projectrunner.FileRequest
	ClaimToken string
	Artifact   []byte
}

const fileRunColumns = `id,project_id,unit_id,asset_id,plan_id,coalesce(review_id::text,''),actor_id,snapshot_sha256,state,reason,created_at,queue_until,started_at,deadline,ended_at,idempotency_key,request_id,step_id,coalesce(claim_token::text,''),coalesce(request_sha256,''),request,receipt`

func (s *FileStore) transaction(ctx context.Context, fn func(context.Context) error) error {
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
func (s *FileStore) load(ctx context.Context, projectID, id string) (FileRun, error) {
	var r FileRun
	var raw, receipt []byte
	err := s.db.Row(ctx, `SELECT `+fileRunColumns+` FROM release_file_runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, projectID, id).Scan(&r.ID, &r.ProjectID, &r.UnitID, &r.AssetID, &r.PlanID, &r.ReviewID, &r.ActorID, &r.SnapshotSHA256, &r.State, &r.Reason, &r.CreatedAt, &r.QueueUntil, &r.StartedAt, &r.Deadline, &r.EndedAt, &r.key, &r.requestID, &r.stepID, &r.claimToken, &r.requestSHA, &raw, &receipt)
	if err != nil {
		return r, err
	}
	if len(raw) > 0 {
		q, e := projectrunner.DecodeFileRequest(raw)
		if e != nil {
			return r, e
		}
		digest, _ := q.Digest()
		b := q.Binding
		if b.ProjectID != r.ProjectID || b.PlanID != r.PlanID || b.PlanSHA256 != r.SnapshotSHA256 || b.RunID != r.ID || b.ActorID != r.ActorID || b.TargetID != r.AssetID || b.RequestID != r.requestID || b.StepID != r.stepID || q.UnitID != r.UnitID || digest != r.requestSHA {
			return r, fault.Conflict
		}
		// pgx stores timestamptz in whole microseconds. Keep the original
		// request (and its full precision) for digest and receipt verification.
		if r.StartedAt == nil || r.Deadline == nil || !q.IssuedAt.Truncate(time.Microsecond).Equal(*r.StartedAt) || !q.Deadline.Truncate(time.Microsecond).Equal(*r.Deadline) {
			return r, fault.Conflict
		}
		r.Request = &q
		if len(receipt) > 0 {
			rc, e := projectrunner.DecodeFileReceipt(receipt, q)
			if e == nil && (rc.State != r.State || rc.Reason != r.Reason) {
				return r, fault.Conflict
			}
			if e != nil {
				return r, e
			}
			r.Receipt = &rc
		}
	}
	return r, nil
}
func (s *FileStore) event(ctx context.Context, r FileRun, actor, from, action string) error {
	// Display the authoritative transition timestamp already stored on the run.
	// Queue events retain database time, while execution events use the lease clock.
	tag, err := s.db.Exec(ctx, `INSERT INTO release_file_events(run_id,from_state,to_state,reason,created_at)
 SELECT id,$2,state,reason,COALESCE(ended_at,started_at,created_at) FROM release_file_runs WHERE id=$1 AND state=$3 AND reason=$4`, r.ID, from, r.State, r.Reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fault.Conflict
	}
	return s.audit(ctx, FileAudit{ActorID: actor, ProjectID: r.ProjectID, RunID: r.ID, Action: action, FromState: from, ToState: string(r.State)})
}
func filePlan(plan ReleasePlanDetail, target FileTarget) error {
	snap := plan.Snapshot
	if plan.ConfigurationChanged || snap.Runtime == nil || snap.Runtime.Deployment == nil || ValidateRuntime(snap.Unit, snap.Runtime) != nil {
		return fault.Conflict
	}
	if iisMode(snap.Unit.Mode) {
		b, err := iisBinding(snap)
		if err != nil || target.Compose || b.ScopeSHA256 != target.IISScopeSHA256 || snap.Unit.TargetOS != "windows" {
			return fault.Conflict
		}
	} else if target.IISScopeSHA256 != "" || (snap.Unit.Mode != "files" && snap.Unit.Mode != "docker-compose") || (snap.Unit.Mode == "docker-compose") != target.Compose || snap.Unit.TargetOS != "linux" {
		return fault.Conflict
	}
	if target.Compose && len(snap.Variables) != 0 {
		return fault.Conflict
	}
	if target.Platform != (projectrunner.Platform{OS: snap.Unit.TargetOS, Architecture: snap.Unit.TargetArch}) || !ValidID(target.RunnerID) || projectrunner.FileDirectoryDigest(snap.Runtime.Deployment.Directory) != target.DirectorySHA256 {
		return fault.Conflict
	}
	return nil
}
func (s *FileStore) Create(ctx context.Context, actor, projectID, planID string, in FileRunInput, target FileTarget, authorize ReviewAuthorize) (FileRun, error) {
	var out FileRun
	if !ValidID(in.IdempotencyKey) || !ValidID(in.AssetID) || !ValidID(planID) || !artifactHash.MatchString(in.SnapshotSHA256) || in.ReviewID != "" && !ValidID(in.ReviewID) || authorize == nil {
		return out, fault.Invalid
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
		if e = filePlan(plan, target); e != nil {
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
		e = s.db.Row(c, `SELECT id FROM release_file_runs WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, projectID, actor, in.IdempotencyKey).Scan(&existing)
		if e == nil {
			out, e = s.load(c, projectID, existing)
			if e != nil {
				return e
			}
			if out.PlanID != plan.ID || out.SnapshotSHA256 != in.SnapshotSHA256 || out.AssetID != in.AssetID || out.ReviewID != in.ReviewID {
				return fault.Conflict
			}
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		var count int
		if e = s.db.Row(c, `SELECT count(*) FROM release_file_runs WHERE project_id=$1`, projectID).Scan(&count); e != nil {
			return e
		}
		if count >= MaxFileRuns {
			return fault.Conflict
		}
		if _, e = s.db.Exec(c, `INSERT INTO release_file_instances(project_id,unit_id,asset_id,runner_id) VALUES($1,$2,$3,$4) ON CONFLICT(unit_id,asset_id) DO NOTHING`, projectID, plan.UnitID, in.AssetID, target.RunnerID); e != nil {
			return e
		}
		var runner string
		var quarantined bool
		if e = s.db.Row(c, `SELECT runner_id,quarantined FROM release_file_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 FOR UPDATE`, projectID, plan.UnitID, in.AssetID).Scan(&runner, &quarantined); e != nil {
			return e
		}
		if runner != target.RunnerID || quarantined {
			return fault.Conflict
		}
		var id string
		if e = s.db.Row(c, `INSERT INTO release_file_runs(project_id,unit_id,asset_id,plan_id,review_id,actor_id,idempotency_key,snapshot_sha256) VALUES($1,$2,$3,$4,NULLIF($5,'')::uuid,$6,$7,$8) RETURNING id`, projectID, plan.UnitID, in.AssetID, planID, in.ReviewID, actor, in.IdempotencyKey, in.SnapshotSHA256).Scan(&id); e != nil {
			return e
		}
		if e = s.projects.bindRolloutRun(c, actor, projectID, plan.ID, plan.UnitID, in.AssetID, id, in.Rollout); e != nil {
			return e
		}
		out, e = s.load(c, projectID, id)
		if e != nil {
			return e
		}
		return s.event(c, out, actor, "", "project.files.queued")
	})
	if err != nil {
		return FileRun{}, err
	}
	return out, nil
}
func (s *FileStore) Get(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) (FileRun, error) {
	var out FileRun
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
		return FileRun{}, err
	}
	return out, nil
}
func (s *FileStore) Begin(ctx context.Context, actor, projectID, id string, target FileTarget, authorize ReviewAuthorize) (FileDispatch, error) {
	var out FileDispatch
	if !ValidID(id) || authorize == nil {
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
		if r.State != projectrunner.Queued {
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
		if e = filePlan(plan, target); e != nil {
			return e
		}
		var now time.Time
		if e = s.db.Row(c, `SELECT clock_timestamp()`).Scan(&now); e != nil {
			return e
		}
		if !now.Before(r.QueueUntil) {
			return fault.Conflict
		}
		var runner string
		var revision, epoch int64
		var quarantine bool
		if e = s.db.Row(c, `SELECT runner_id,revision,lease_epoch,quarantined FROM release_file_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 FOR UPDATE`, projectID, r.UnitID, r.AssetID).Scan(&runner, &revision, &epoch, &quarantine); e != nil {
			return e
		}
		if runner != target.RunnerID || quarantine || revision >= 128 || epoch >= 1<<62 {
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
		// The control plane signs this lease. Its clock also checks the grant
		// before sending, independently of the database's queue clock.
		now = time.Now().UTC().Truncate(time.Microsecond)
		q := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: r.requestID, ProjectID: r.ProjectID, PlanID: r.PlanID, PlanSHA256: r.SnapshotSHA256, RunID: r.ID, TargetID: r.AssetID, StepID: r.stepID, ActorID: actor, RunnerID: runner, LeaseEpoch: epoch + 1}, UnitID: r.UnitID, Operation: projectrunner.ApplyFiles, Platform: target.Platform, ArtifactSHA256: artifact.SHA256, ArtifactSize: artifact.Size, ExpectedRevision: revision, IssuedAt: now, Deadline: now.Add(10 * time.Minute)}
		if target.Retention {
			q.RetainVersions = plan.Snapshot.Runtime.Deployment.RetainVersions
		}
		if target.Compose {
			// Compose uses a manifest included in the immutable artifact.
			d := plan.Snapshot.Runtime.Deployment.Compose
			identity := projectcompose.Identity{ProjectID: r.ProjectID, UnitID: r.UnitID}
			def, err := projectcompose.Render(identity, target.Platform.Architecture, *d)
			if err != nil {
				return err
			}
			h := plan.Snapshot.Runtime.Health
			q.Compose = &projectrunner.ComposeBinding{DefinitionSHA256: def.SHA256, Health: projectprocess.Health{Kind: h.Kind, Port: h.Port, Path: h.Path, TLS: h.TLS, ExpectedStatus: h.ExpectedStatus, Timeout: time.Duration(h.TimeoutSeconds) * time.Second, Interval: time.Duration(h.IntervalSeconds) * time.Second, Attempts: h.Attempts}}
			if _, err = projectcompose.ArchiveConfig(c, data, identity, target.Platform.Architecture, def.SHA256); err != nil || !projectcompose.HealthPortAllowed(*d, q.Compose.Health) {
				return fault.Conflict
			}
		}
		if target.IISScopeSHA256 != "" {
			b, err := iisBinding(plan.Snapshot)
			if err != nil || b.ScopeSHA256 != target.IISScopeSHA256 {
				return fault.Conflict
			}
			q.IIS = b
		}
		digest, e := q.Digest()
		if e != nil {
			return e
		}
		raw, _ := json.Marshal(q)
		token := uuid.NewString()
		if _, e = s.db.Exec(c, `UPDATE release_file_instances SET lease_epoch=$4,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3`, projectID, r.UnitID, r.AssetID, epoch+1); e != nil {
			return e
		}
		if _, e = s.db.Exec(c, `UPDATE release_file_runs SET state='running',claim_token=$3,request=$4,request_sha256=$5,started_at=$6,deadline=$7 WHERE project_id=$1 AND id=$2`, projectID, id, token, raw, digest, now, q.Deadline); e != nil {
			return e
		}
		r.State = projectrunner.Running
		if e = s.event(c, r, actor, "queued", "project.files.dispatched"); e != nil {
			return e
		}
		out = FileDispatch{Request: q, ClaimToken: token, Artifact: data}
		return nil
	})
	if err != nil {
		return FileDispatch{}, err
	}
	return out, nil
}

// The previous healthy release is an instance fact, independent of what an
// authenticated agent claims to have restored.
func (s *FileStore) validateRecovery(ctx context.Context, run FileRun, receipt projectrunner.FileReceipt) error {
	if receipt.State != projectrunner.Failed {
		return nil
	}
	var digest string
	err := s.db.Row(ctx, `SELECT COALESCE((SELECT request->>'artifactSha256' FROM release_file_runs WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND state='succeeded' ORDER BY (receipt->>'revision')::bigint DESC LIMIT 1),'')`, run.ProjectID, run.UnitID, run.AssetID).Scan(&digest)
	if err != nil {
		return err
	}
	if digest != receipt.CurrentArtifactSHA256 {
		return fault.Conflict
	}
	return nil
}
func (s *FileStore) Complete(ctx context.Context, actor, projectID, id, token string, raw []byte, authorize ReviewAuthorize) error {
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
		receipt, e := projectrunner.DecodeFileReceipt(raw, *r.Request)
		if e != nil {
			return e
		}
		now := time.Now().UTC()
		if !now.Before(r.Request.Deadline) || receipt.FinishedAt.After(now) || !receipt.ConfirmedAt.IsZero() {
			return fault.Conflict
		}
		if e = s.validateRecovery(c, r, receipt); e != nil {
			return e
		}
		canonical, _ := json.Marshal(receipt)
		tag, e := s.db.Exec(c, `UPDATE release_file_instances SET revision=$4,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND revision=$5 AND lease_epoch=$6 AND runner_id=$7 AND NOT quarantined`, projectID, r.UnitID, r.AssetID, receipt.Revision, r.Request.ExpectedRevision, r.Request.Binding.LeaseEpoch, r.Request.Binding.RunnerID)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return fault.Conflict
		}
		if _, e = s.db.Exec(c, `UPDATE release_file_runs SET state=$5,reason=$6,receipt=$3,ended_at=$4 WHERE project_id=$1 AND id=$2`, projectID, id, canonical, now, receipt.State, receipt.Reason); e != nil {
			return e
		}
		r.State, r.Reason = receipt.State, receipt.Reason
		return s.event(c, r, actor, "running", "project.files."+string(r.State))
	})
}

// Lost records dispatch uncertainty even after actor revocation. The opaque
// claim token is internal and never exposed by the browser API.
func (s *FileStore) Lost(ctx context.Context, projectID, id, token string) error {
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
		if _, e = s.db.Exec(c, `UPDATE release_file_runs SET state='unknown',reason='dispatch_result_unknown',ended_at=$3 WHERE project_id=$1 AND id=$2`, projectID, id, time.Now().UTC()); e != nil {
			return e
		}
		r.State = projectrunner.Unknown
		r.Reason = "dispatch_result_unknown"
		return s.event(c, r, "", "running", "project.files.unknown")
	})
}
func (s *FileStore) Cancel(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) error {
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
		if _, e = s.db.Exec(c, `UPDATE release_file_runs SET state=$3,reason=$4,ended_at=CASE WHEN state='queued' THEN clock_timestamp() ELSE $5::timestamptz END WHERE project_id=$1 AND id=$2`, projectID, id, r.State, r.Reason, time.Now().UTC()); e != nil {
			return e
		}
		return s.event(c, r, actor, from, "project.files.cancelled")
	})
}
func (s *FileStore) Guard(ctx context.Context, actor, projectID, id, token string, authorize ReviewAuthorize) error {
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
