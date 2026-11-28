package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/postgres"
	"puppeteer/backend/internal/platform/projectrunner"
)

const MaxProbeRuns = 1000

// ProbeStore is an INTERNAL single-target probe repository, not a network API.
// Dispatch mutations own their transaction, so Begin never returns an uncommitted
// request. ReconcileTx instead joins the caller's password/MFA security transaction.
// The audit port must write through the supplied transaction context.
type ProbeStore struct {
	db       *postgres.DB
	projects *Service
	audit    func(context.Context, ProbeAudit) error
}
type ProbeAudit struct{ ActorID, ProjectID, RunID, StepID, Action, FromState, ToState string }
type ProbeAuthorize func(context.Context, string, string) error // fresh actor/module/asset/policy authorization
type ProbeRunInput struct{ IdempotencyKey, SnapshotSHA256, AssetID string }
type ProbeRun struct {
	ID, ProjectID, PlanID, SnapshotSHA256, ActorID, StepID, AssetID string
	State                                                           projectrunner.State
	Reason                                                          string
	CreatedAt, QueueUntil                                           time.Time
	StartedAt, Deadline, EndedAt                                    *time.Time
	Request                                                         *projectrunner.Request
	Receipt                                                         *projectrunner.Receipt
	ReconciledAt                                                    *time.Time
	ReconciledBy, ReconciliationNote                                string
	key, requestID, token, requestSHA, receiptSHA                   string
	platform                                                        projectrunner.Platform
	epoch                                                           int64
}
type ProbeDispatch struct {
	Request    projectrunner.Request
	ClaimToken string
}

func NewProbeStore(db *postgres.DB, audit func(context.Context, ProbeAudit) error) *ProbeStore {
	return &ProbeStore{db: db, projects: New(db), audit: audit}
}
func (s *ProbeStore) transaction(ctx context.Context, fn func(context.Context) error) error {
	if s.audit == nil || s.db.InTransaction(ctx) {
		return fault.Conflict
	}
	err := s.db.Within(ctx, fn)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && (pe.Code == "23505" || pe.Code == "23503") {
		return fault.Conflict
	}
	return err
}
func (s *ProbeStore) now(ctx context.Context) (time.Time, error) {
	var now time.Time
	err := s.db.Row(ctx, `SELECT clock_timestamp()`).Scan(&now)
	return now.UTC(), err
}

const probeColumns = `r.id,r.project_id,r.plan_id,r.snapshot_sha256,r.actor_id,r.idempotency_key,r.created_at,r.queue_until,t.id,t.asset_id,t.state,t.reason,t.request_id,t.target_os,t.target_arch,t.lease_epoch,coalesce(t.claim_token::text,''),t.request,coalesce(t.request_sha256,''),t.receipt,coalesce(t.receipt_sha256,''),t.started_at,t.deadline,t.ended_at,t.reconciled_at,coalesce(t.reconciled_by::text,''),coalesce(t.reconciliation_note,'')`

func (s *ProbeStore) load(ctx context.Context, projectID, id string) (ProbeRun, error) {
	return s.loadLocked(ctx, projectID, id, false)
}
func (s *ProbeStore) loadLocked(ctx context.Context, projectID, id string, skipLocked bool) (ProbeRun, error) {
	var r ProbeRun
	var request, receipt []byte
	query := `SELECT ` + probeColumns + ` FROM release_probe_runs r JOIN release_probe_steps t ON t.run_id=r.id WHERE r.project_id=$1 AND r.id=$2 FOR UPDATE OF r,t`
	if skipLocked {
		query += ` SKIP LOCKED`
	}
	err := s.db.Row(ctx, query, projectID, id).Scan(&r.ID, &r.ProjectID, &r.PlanID, &r.SnapshotSHA256, &r.ActorID, &r.key, &r.CreatedAt, &r.QueueUntil, &r.StepID, &r.AssetID, &r.State, &r.Reason, &r.requestID, &r.platform.OS, &r.platform.Architecture, &r.epoch, &r.token, &request, &r.requestSHA, &receipt, &r.receiptSHA, &r.StartedAt, &r.Deadline, &r.EndedAt, &r.ReconciledAt, &r.ReconciledBy, &r.ReconciliationNote)
	if err != nil {
		return ProbeRun{}, err
	}
	if len(request) > 0 {
		q, err := projectrunner.DecodeRequest(request)
		if err != nil {
			return ProbeRun{}, err
		}
		digest, _ := q.Digest()
		b := q.Binding
		if b.ProjectID != r.ProjectID || b.PlanID != r.PlanID || b.PlanSHA256 != r.SnapshotSHA256 || b.RunID != r.ID || b.StepID != r.StepID || b.TargetID != r.AssetID || b.ActorID != r.ActorID || b.RequestID != r.requestID || b.LeaseEpoch != r.epoch || q.Platform != r.platform || digest != r.requestSHA || r.StartedAt == nil || r.Deadline == nil || !q.IssuedAt.Equal(*r.StartedAt) || !q.Deadline.Equal(*r.Deadline) {
			return ProbeRun{}, fault.Conflict
		}
		r.Request = &q
		if len(receipt) > 0 {
			rc, e := projectrunner.DecodeReceipt(receipt, q)
			if e != nil {
				return ProbeRun{}, e
			}
			if rc.State != r.State || receiptHash(rc) != r.receiptSHA {
				return ProbeRun{}, fault.Conflict
			}
			r.Receipt = &rc
		}
	}
	return r, nil
}
func receiptHash(r projectrunner.Receipt) string {
	r.StartedAt, r.FinishedAt = r.StartedAt.UTC(), r.FinishedAt.UTC()
	raw, _ := json.Marshal(r)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func (s *ProbeStore) event(ctx context.Context, r ProbeRun, actor string, from projectrunner.State, action string) error {
	if _, err := s.db.Exec(ctx, `INSERT INTO release_probe_events(run_id,from_state,to_state,reason) VALUES($1,$2,$3,$4)`, r.ID, from, r.State, r.Reason); err != nil {
		return err
	}
	return s.audit(ctx, ProbeAudit{actor, r.ProjectID, r.ID, r.StepID, action, string(from), string(r.State)})
}
func (s *ProbeStore) Enqueue(ctx context.Context, actor, projectID, planID string, in ProbeRunInput, authorize ProbeAuthorize) (ProbeRun, error) {
	var out ProbeRun
	if !ValidID(in.IdempotencyKey) || !ValidID(in.AssetID) || !ValidID(planID) || authorize == nil {
		return out, fault.Invalid
	}
	in.IdempotencyKey, in.AssetID = strings.ToLower(in.IdempotencyKey), strings.ToLower(in.AssetID)
	err := s.transaction(ctx, func(c context.Context) error {
		if err := s.projects.editConfiguration(c, actor, projectID); err != nil {
			return err
		}
		if err := authorize(c, actor, in.AssetID); err != nil {
			return err
		}
		var existing string
		err := s.db.Row(c, `SELECT id FROM release_probe_runs WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, projectID, actor, in.IdempotencyKey).Scan(&existing)
		if err == nil {
			out, err = s.load(c, projectID, existing)
			if err != nil {
				return err
			}
			if out.PlanID != strings.ToLower(planID) || out.SnapshotSHA256 != in.SnapshotSHA256 || out.AssetID != in.AssetID {
				return fault.Conflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		plan, err := s.projects.ReleasePlan(c, actor, projectID, planID)
		if err != nil {
			return err
		}
		if plan.SnapshotSHA256 != in.SnapshotSHA256 || plan.ConfigurationChanged {
			return fault.Conflict
		}
		found := false
		for _, target := range plan.Snapshot.Targets {
			if target.AssetID == in.AssetID {
				found = true
			}
		}
		if !found {
			return fault.Invalid
		}
		var count int
		if err = s.db.Row(c, `SELECT count(*) FROM release_probe_runs WHERE project_id=$1`, projectID).Scan(&count); err != nil {
			return err
		}
		if count >= MaxProbeRuns {
			return fault.Conflict
		}
		var id string
		if err = s.db.Row(c, `INSERT INTO release_probe_runs(project_id,plan_id,snapshot_sha256,actor_id,idempotency_key) VALUES($1,$2,$3,$4,$5) RETURNING id`, projectID, planID, in.SnapshotSHA256, actor, in.IdempotencyKey).Scan(&id); err != nil {
			return err
		}
		if _, err = s.db.Exec(c, `INSERT INTO release_probe_steps(run_id,project_id,plan_id,asset_id,target_os,target_arch) VALUES($1,$2,$3,$4,$5,$6)`, id, projectID, planID, in.AssetID, plan.Snapshot.Unit.TargetOS, plan.Snapshot.Unit.TargetArch); err != nil {
			return err
		}
		out, err = s.load(c, projectID, id)
		if err != nil {
			return err
		}
		return s.event(c, out, actor, "", "project.probes.queued")
	})
	if err != nil {
		return ProbeRun{}, err
	}
	return out, nil
}

// Get requires current target authorization. An eventual browser DTO must redact
// rather than serialize these internal records or authenticated runner requests.
func (s *ProbeStore) Get(ctx context.Context, actor, projectID, id string, authorize ProbeAuthorize) (ProbeRun, error) {
	var out ProbeRun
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
		return ProbeRun{}, err
	}
	return out, nil
}
func (s *ProbeStore) Begin(ctx context.Context, actor, projectID, id string, cap projectrunner.Capability, authorize ProbeAuthorize) (ProbeDispatch, error) {
	var out ProbeDispatch
	if !ValidID(id) || authorize == nil {
		return out, fault.Invalid
	}
	err := s.transaction(ctx, func(c context.Context) error {
		if err := s.projects.editConfiguration(c, actor, projectID); err != nil {
			return err
		}
		r, err := s.load(c, projectID, id)
		if err != nil {
			return err
		}
		if r.ActorID != actor {
			return fault.Denied
		}
		if r.State != projectrunner.Queued {
			return fault.Conflict
		}
		if err = authorize(c, actor, r.AssetID); err != nil {
			return err
		}
		plan, err := s.projects.ReleasePlan(c, actor, projectID, r.PlanID)
		if err != nil {
			return err
		}
		if plan.ConfigurationChanged || plan.SnapshotSHA256 != r.SnapshotSHA256 {
			return fault.Conflict
		}
		now, err := s.now(c)
		if err != nil {
			return err
		}
		if !now.Before(r.QueueUntil) {
			return fault.Conflict
		}
		q := projectrunner.Request{Binding: projectrunner.Binding{Protocol: projectrunner.Protocol, RequestID: r.requestID, ProjectID: r.ProjectID, PlanID: r.PlanID, PlanSHA256: r.SnapshotSHA256, RunID: r.ID, TargetID: r.AssetID, StepID: r.StepID, ActorID: actor, RunnerID: cap.RunnerID, LeaseEpoch: 1}, Operation: projectrunner.ProbeHost, Platform: r.platform, IssuedAt: now, Deadline: now.Add(time.Minute)}
		digest, err := q.Digest()
		if err != nil {
			return err
		}
		grant := projectrunner.Grant{Binding: q.Binding, RequestSHA256: digest, Operation: q.Operation, Platform: q.Platform, ExpiresAt: q.Deadline}
		attempt, err := projectrunner.NewAttempt(q)
		if err != nil {
			return err
		}
		if _, err = attempt.Begin(now, grant, cap); err != nil {
			return err
		}
		raw, err := json.Marshal(q)
		if err != nil {
			return err
		}
		token := uuid.NewString()
		if _, err = s.db.Exec(c, `UPDATE release_probe_steps SET state='running',lease_epoch=1,claim_token=$2,request=$3,request_sha256=$4,started_at=$5,deadline=$6 WHERE id=$1`, r.StepID, token, raw, digest, now, q.Deadline); err != nil {
			return err
		}
		r.State = projectrunner.Running
		if err = s.event(c, r, actor, projectrunner.Queued, "project.probes.dispatched"); err != nil {
			return err
		}
		out = ProbeDispatch{q, token}
		return nil
	})
	if err != nil {
		return ProbeDispatch{}, err
	}
	return out, nil
}

func (s *ProbeStore) Complete(ctx context.Context, projectID, id, token string, raw []byte, cap projectrunner.Capability, authorize ProbeAuthorize) error {
	if !ValidID(projectID) || !ValidID(id) || !ValidID(token) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		// Always acquire the project before the run/step, including worker calls.
		if _, err := s.db.Exec(c, `SELECT id FROM release_projects WHERE id=$1 FOR UPDATE`, projectID); err != nil {
			return err
		}
		r, err := s.load(c, projectID, id)
		if err != nil {
			return err
		}
		if r.token != token || r.Request == nil {
			return fault.Denied
		}
		if err = s.projects.editConfiguration(c, r.ActorID, projectID); err != nil {
			return err
		}
		if err = authorize(c, r.ActorID, r.AssetID); err != nil {
			return err
		}
		q := *r.Request
		if cap.RunnerID != q.Binding.RunnerID || cap.Platform != q.Platform || cap.Protocol != projectrunner.Protocol || len(cap.Operations) != 1 || cap.Operations[0] != projectrunner.ProbeHost {
			return fault.Denied
		}
		rc, err := projectrunner.DecodeReceipt(raw, q)
		if err != nil {
			return err
		}
		if (r.State == projectrunner.Succeeded || r.State == projectrunner.Failed) && r.receiptSHA == receiptHash(rc) {
			return nil
		}
		if r.State != projectrunner.Running {
			return fault.Conflict
		}
		now, err := s.now(c)
		if err != nil {
			return err
		}
		g := projectrunner.Grant{Binding: q.Binding, RequestSHA256: r.requestSHA, Operation: q.Operation, Platform: q.Platform, ExpiresAt: q.Deadline}
		a, err := projectrunner.NewAttempt(q)
		if err != nil {
			return err
		}
		a, err = a.Begin(q.IssuedAt, g, cap)
		if err != nil {
			return err
		}
		a, err = a.Complete(now, g, cap, rc)
		if err != nil {
			return err
		}
		canonical, _ := json.Marshal(rc)
		if _, err = s.db.Exec(c, `UPDATE release_probe_steps SET state=$2,reason=$3,receipt=$4,receipt_sha256=$5,ended_at=$6 WHERE id=$1`, r.StepID, a.State(), a.Reason(), canonical, a.ResultSHA256(), now); err != nil {
			return err
		}
		from := r.State
		r.State, r.Reason = a.State(), a.Reason()
		return s.event(c, r, r.ActorID, from, "project.probes.completed")
	})
}
func (s *ProbeStore) stop(ctx context.Context, r ProbeRun, actor, reason string) error {
	from := r.State
	if from == projectrunner.Queued {
		r.State = projectrunner.Cancelled
	} else if from == projectrunner.Running {
		r.State = projectrunner.Unknown
	} else {
		return nil
	}
	r.Reason = reason
	if _, err := s.db.Exec(ctx, `UPDATE release_probe_steps SET state=$2,reason=$3,ended_at=clock_timestamp() WHERE id=$1`, r.StepID, r.State, r.Reason); err != nil {
		return err
	}
	action := "project.probes.cancelled"
	if r.State == projectrunner.Unknown {
		action = "project.probes.unknown"
	}
	return s.event(ctx, r, actor, from, action)
}
func (s *ProbeStore) Cancel(ctx context.Context, actor, projectID, id string) error {
	if !ValidID(id) {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, err := s.projects.lock(c, actor, projectID); err != nil {
			return err
		} // permits cleanup after archive or asset revocation
		r, err := s.load(c, projectID, id)
		if err != nil {
			return err
		}
		reason := "cancelled_before_dispatch"
		if r.State == projectrunner.Running {
			reason = "cancel_requested_after_dispatch"
		}
		return s.stop(c, r, actor, reason)
	})
}

// Expire only handles a known run after its persisted clock deadline. It never
// accepts caller timestamps, claims or scope, and never releases unknown holds.
func (s *ProbeStore) Expire(ctx context.Context, projectID, id string) error {
	_, _, err := s.expire(ctx, projectID, id, false)
	return err
}

// ExpireAvailable avoids waiting behind live operations. Project locks precede
// run/step locks, matching Begin/Complete. Skipped records are revisited on wrap.
func (s *ProbeStore) ExpireAvailable(ctx context.Context, projectID, id string) (changed, skipped bool, err error) {
	return s.expire(ctx, projectID, id, true)
}
func (s *ProbeStore) expire(ctx context.Context, projectID, id string, skipLocked bool) (changed, skipped bool, err error) {
	if !ValidID(projectID) || !ValidID(id) {
		return false, false, fault.Invalid
	}
	err = s.transaction(ctx, func(c context.Context) error {
		query := `SELECT id FROM release_projects WHERE id=$1 FOR UPDATE`
		if skipLocked {
			query += ` SKIP LOCKED`
		}
		var project string
		e := s.db.Row(c, query, projectID).Scan(&project)
		if skipLocked && errors.Is(e, pgx.ErrNoRows) {
			skipped = true
			return nil
		}
		if e != nil {
			return e
		}
		r, err := s.loadLocked(c, projectID, id, skipLocked)
		if skipLocked && errors.Is(err, pgx.ErrNoRows) {
			skipped = true
			return nil
		}
		if err != nil {
			return err
		}
		now, err := s.now(c)
		if err != nil {
			return err
		}
		if r.State == projectrunner.Queued && !now.Before(r.QueueUntil) {
			changed = true
			return s.stop(c, r, "", "queue_expired")
		}
		if r.State == projectrunner.Running && r.Deadline != nil && !now.Before(*r.Deadline) {
			changed = true
			return s.stop(c, r, "", "dispatch_result_unknown")
		}
		return nil
	})
	if err != nil {
		return false, false, err
	}
	return changed, skipped, nil
}

// Interrupt records a failed transport after committed dispatch. A claim holder
// may report uncertainty even after actor revocation; it cannot claim success or
// release the asset. Invalid tokens and already-terminal results cannot be changed.
func (s *ProbeStore) Interrupt(ctx context.Context, projectID, id, token string) error {
	if !ValidID(projectID) || !ValidID(id) || !ValidID(token) {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, err := s.db.Exec(c, `SELECT id FROM release_projects WHERE id=$1 FOR UPDATE`, projectID); err != nil {
			return err
		}
		r, err := s.load(c, projectID, id)
		if err != nil {
			return err
		}
		if r.token != token {
			return fault.Denied
		}
		if r.State != projectrunner.Running {
			return nil
		}
		return s.stop(c, r, "", "dispatch_result_unknown")
	})
}

// QuarantineRestore runs ONLY inside the offline restore transaction. The
// surrounding application verifies the staging database. No restored work resumes.
func (s *ProbeStore) QuarantineRestore(ctx context.Context) error {
	if !s.db.InTransaction(ctx) || s.audit == nil {
		return fault.Conflict
	}
	rows, err := s.db.Rows(ctx, `SELECT r.project_id,r.id FROM release_probe_runs r JOIN release_probe_steps t ON t.run_id=r.id WHERE t.state IN ('queued','running') ORDER BY r.project_id,r.id`)
	if err != nil {
		return err
	}
	type key struct{ project, id string }
	keys := []key{}
	for rows.Next() {
		var k key
		if err = rows.Scan(&k.project, &k.id); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, k)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, k := range keys {
		r, e := s.load(ctx, k.project, k.id)
		if e != nil {
			return e
		}
		if e = s.stop(ctx, r, "", "restored_requires_review"); e != nil {
			return e
		}
	}
	return nil
}
