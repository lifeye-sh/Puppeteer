package projectrelease

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
)

// The application never dispatches an attempt read back from history. Only
// the caller that committed the original registration receives its artifact.
type WindowsRun struct {
	ID, ProjectID, UnitID, PlanID, AssetID, ActorID, ReviewID string
	State                                                     projectrunner.State
	Scope                                                     projectwindowsjob.Scope
	Preparation                                               projectwindowsjob.PreparationQuery
	Prepared                                                  *projectwindowsjob.PreparedExecution
}

func (s *ServiceRunStore) loadWindows(ctx context.Context, projectID, id string) (WindowsRun, error) {
	var r WindowsRun
	var scope, prep, prepared []byte
	var started, deadline time.Time
	e := s.db.Row(ctx, `SELECT id,project_id,unit_id,plan_id,asset_id,actor_id,coalesce(review_id::text,''),state,scope,preparation,prepared,started_at,deadline FROM release_windows_runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, projectID, id).Scan(&r.ID, &r.ProjectID, &r.UnitID, &r.PlanID, &r.AssetID, &r.ActorID, &r.ReviewID, &r.State, &scope, &prep, &prepared, &started, &deadline)
	if e != nil {
		return r, e
	}
	if projectrunner.DecodeBounded(scope, &r.Scope) != nil || projectrunner.DecodeBounded(prep, &r.Preparation) != nil || r.Preparation.Validate(r.Scope) != nil {
		return r, fault.Conflict
	}
	f := r.Preparation.Files
	b := f.Binding
	if b.ProjectID != r.ProjectID || b.PlanID != r.PlanID || b.TargetID != r.AssetID || b.RunID != r.ID || b.ActorID != r.ActorID || f.UnitID != r.UnitID || !f.IssuedAt.Equal(started) || !f.Deadline.Equal(deadline) {
		return r, fault.Conflict
	}
	if len(prepared) > 0 {
		var p projectwindowsjob.PreparedExecution
		if projectrunner.DecodeBounded(prepared, &p) != nil || p.Validate(r.Scope) != nil || p.Preparation != r.Preparation {
			return r, fault.Conflict
		}
		r.Prepared = &p
	}
	return r, nil
}

type WindowsDispatch struct {
	Run      WindowsRun
	Request  projectwindowsjob.PrepareRequest
	Artifact []byte
}

// ExistingWindows returns an authorized historical result even when a reconnect,
// expired approval or lost HTTP response prevents starting a new operation.
func (s *ServiceRunStore) ExistingWindows(ctx context.Context, actor, projectID, planID string, in ServiceRunInput, auth ReviewAuthorize) (string, error) {
	if !ValidID(in.IdempotencyKey) || !ValidID(in.AssetID) || !ValidID(planID) || !artifactHash.MatchString(in.SnapshotSHA256) || in.ReviewID != "" && !ValidID(in.ReviewID) || auth == nil {
		return "", fault.Invalid
	}
	if _, e := s.projects.access(ctx, actor, projectID, false); e != nil {
		return "", e
	}
	var id string
	e := s.db.Row(ctx, `SELECT id FROM release_windows_runs WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, projectID, actor, in.IdempotencyKey).Scan(&id)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	r, e := s.loadWindows(ctx, projectID, id)
	if e != nil {
		return "", e
	}
	if e = auth(ctx, actor, r.AssetID); e != nil {
		return "", e
	}
	if r.PlanID != strings.ToLower(planID) || r.AssetID != strings.ToLower(in.AssetID) || r.ReviewID != strings.ToLower(in.ReviewID) || r.Preparation.Files.Binding.PlanSHA256 != in.SnapshotSHA256 {
		return "", fault.Conflict
	}
	return id, nil
}

func (s *ServiceRunStore) StartWindows(ctx context.Context, actor, projectID, planID string, in ServiceRunInput, target WindowsPlanTarget, auth ReviewAuthorize, vaultKey []byte) (WindowsDispatch, error) {
	var out WindowsDispatch
	if auth == nil || !ValidID(projectID) || !ValidID(planID) || !ValidID(in.IdempotencyKey) || !ValidID(in.AssetID) || !artifactHash.MatchString(in.SnapshotSHA256) || in.ReviewID != "" && !ValidID(in.ReviewID) {
		return out, fault.Invalid
	}
	in.AssetID = strings.ToLower(in.AssetID)
	in.ReviewID = strings.ToLower(in.ReviewID)
	err := s.transaction(ctx, func(c context.Context) error {
		// Serialize idempotency lookup, run quotas and instance reservation
		// before any plan reads take a shared project lock.
		if _, e := s.projects.access(c, actor, projectID, true); e != nil {
			return e
		}
		if e := s.projects.ValidatePlanReview(c, actor, projectID, planID, in.ReviewID, auth); e != nil {
			return e
		}
		plan, e := s.projects.ReleasePlan(c, actor, projectID, planID)
		if e != nil {
			return e
		}
		if plan.SnapshotSHA256 != in.SnapshotSHA256 || !CheckWindowsPlan(plan, in.AssetID, &target).Compatible {
			return fault.Conflict
		}
		if e = s.checkWindowsConsumer(c, target.Scope); e != nil {
			return e
		}
		var id string
		e = s.db.Row(c, `SELECT id FROM release_windows_runs WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, projectID, actor, in.IdempotencyKey).Scan(&id)
		if e == nil {
			r, e := s.loadWindows(c, projectID, id)
			if e != nil {
				return e
			}
			if r.PlanID != plan.ID || r.AssetID != in.AssetID || r.ReviewID != in.ReviewID || r.Preparation.Files.Binding.PlanSHA256 != in.SnapshotSHA256 {
				return fault.Conflict
			}
			out.Run = r
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		var count int
		if e = s.db.Row(c, `SELECT count(*) FROM release_windows_runs WHERE project_id=$1`, projectID).Scan(&count); e != nil {
			return e
		}
		if count >= MaxServiceRuns {
			return fault.Conflict
		}
		scopeSHA, _ := target.Scope.Digest()
		if _, e = s.db.Exec(c, `INSERT INTO release_service_instances(project_id,unit_id,asset_id,runner_id,scope_sha256) VALUES($1,$2,$3,$4,$5) ON CONFLICT(unit_id,asset_id) DO NOTHING`, projectID, plan.UnitID, in.AssetID, target.RunnerID, scopeSHA); e != nil {
			return e
		}
		var rev, epoch int64
		e = s.db.Row(c, `UPDATE release_service_instances SET lease_epoch=lease_epoch+1,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND runner_id=$4 AND scope_sha256=$5 AND NOT quarantined AND revision<128 AND lease_epoch<4611686018427387904 RETURNING revision,lease_epoch`, projectID, plan.UnitID, in.AssetID, target.RunnerID, scopeSHA).Scan(&rev, &epoch)
		if errors.Is(e, pgx.ErrNoRows) {
			return fault.Conflict
		}
		if e != nil {
			return e
		}
		// A rollback remains scoped to its original asset and the instance
		// revision the operator reviewed. A later deployment needs a fresh plan.
		var staleRollback bool
		if e = s.db.Row(c, `SELECT EXISTS(SELECT 1 FROM release_plans p JOIN release_windows_runs source ON source.id=p.windows_rollback_run_id WHERE p.project_id=$1 AND p.id=$2 AND (source.asset_id<>$3 OR p.windows_rollback_revision<>$4 OR source.scope<>$5::jsonb))`, projectID, plan.ID, in.AssetID, rev, target.Scope).Scan(&staleRollback); e != nil {
			return e
		}
		if staleRollback {
			return fault.Conflict
		}
		artifact, data, e := s.projects.ArtifactData(c, actor, projectID, plan.Snapshot.Artifact.ArtifactID)
		if e != nil {
			return e
		}
		if artifact.SHA256 != plan.Snapshot.Artifact.SHA256 {
			return fault.Conflict
		}
		// The issuer and Agent validate this lease. Store its exact wire time in PostgreSQL.
		now := time.Now().UTC().Truncate(time.Microsecond)
		id = uuid.NewString()
		f := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: projectID, PlanID: plan.ID, PlanSHA256: plan.SnapshotSHA256, RunID: id, TargetID: in.AssetID, StepID: uuid.NewString(), ActorID: actor, RunnerID: target.RunnerID, LeaseEpoch: epoch}, UnitID: plan.UnitID, Operation: projectrunner.ApplyFiles, Platform: target.Platform, ArtifactSHA256: artifact.SHA256, ArtifactSize: artifact.Size, ExpectedRevision: rev, IssuedAt: now, Deadline: now.Add(10 * time.Minute)}
		variables, e := s.projects.resolveDeploymentVariables(c, plan.Snapshot, vaultKey)
		if e != nil {
			return e
		}
		q, e := compileWindowsPreparation(plan, in.AssetID, target, f, variables)
		if e != nil {
			return e
		}
		if e = projectwindowsjob.ValidatePayload(c, target.Scope, q, data); e != nil {
			if c.Err() != nil {
				return c.Err()
			}
			return fault.Invalid
		}
		// Persist only the immutable query. Arguments live in the fixed plan.
		raw, _ := json.Marshal(q.Query())
		scope, _ := json.Marshal(target.Scope)
		_, e = s.db.Exec(c, `INSERT INTO release_windows_runs(id,project_id,plan_id,unit_id,asset_id,actor_id,review_id,idempotency_key,scope,preparation,started_at,deadline) VALUES($1,$2,$3,$4,$5,$6,NULLIF($7,'')::uuid,$8,$9,$10,$11,$12)`, id, projectID, plan.ID, plan.UnitID, in.AssetID, actor, in.ReviewID, in.IdempotencyKey, scope, raw, now, f.Deadline)
		if e != nil {
			return e
		}
		if e = s.projects.bindRolloutRun(c, actor, projectID, plan.ID, plan.UnitID, in.AssetID, id, in.Rollout); e != nil {
			return e
		}
		r, e := s.loadWindows(c, projectID, id)
		if e != nil {
			return e
		}
		if e = s.windowsAudit(c, r, actor, "", "preparing"); e != nil {
			return e
		}
		out = WindowsDispatch{r, q, data}
		return nil
	})
	if err != nil {
		return WindowsDispatch{}, err
	}
	return out, nil
}

func (s *ServiceRunStore) windowsAudit(ctx context.Context, r WindowsRun, actor, from, action string) error {
	return s.audit(ctx, ServiceAudit{ActorID: actor, ProjectID: r.ProjectID, RunID: r.ID, Action: "project.windows." + action, FromState: from, ToState: string(r.State)})
}
func (s *ServiceRunStore) checkWindowsConsumer(ctx context.Context, scope projectwindowsjob.Scope) error {
	if !scope.EnvironmentOnly() {
		return nil
	}
	var ok bool
	err := s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_units consumer JOIN release_units prep ON prep.id=$2 AND prep.project_id=consumer.project_id AND prep.environment_id=consumer.environment_id JOIN release_unit_targets target ON target.unit_id=consumer.id AND target.asset_id=$5 WHERE consumer.project_id=$1 AND consumer.id=$3 AND consumer.mode='windows-service' AND consumer.runtime_config->'deployment'->'windowsService'->>'name'=$4 AND coalesce(consumer.runtime_config->'deployment'->'windowsService'->>'runtimeConsumerUnit','')='')`, scope.Owner.ProjectID, scope.Owner.UnitID, scope.RuntimeConsumerUnit, scope.RuntimeConsumerName, scope.Owner.TargetID).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return fault.Conflict
	}
	return nil
}

// Lock the project first, then the run, followed by its instance/asset.
// Cancellation, restore and grant changes invalidate active wire guards.
func (s *ServiceRunStore) WithWindowsRun(ctx context.Context, actor, projectID, id string, recovery bool, auth ReviewAuthorize, fn func(context.Context, WindowsRun) error) error {
	if !ValidID(id) || auth == nil || fn == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, projectID, true); e != nil {
			return e
		}
		r, e := s.loadWindows(c, projectID, id)
		if e != nil {
			return e
		}
		if recovery {
			if r.State != projectrunner.Unknown && (r.State != projectrunner.Running || time.Now().Before(r.Preparation.Files.Deadline)) {
				return fault.Conflict
			}
			env, e := s.dbEnv(c, projectID, r.UnitID)
			if e != nil {
				return e
			}
			if e = s.projects.AuthorizeEnvironment(c, actor, projectID, env.ID, "operate"); e != nil {
				return e
			}
			if e = auth(c, actor, r.AssetID); e != nil {
				return e
			}
		} else {
			if r.ActorID != actor {
				return fault.Denied
			}
			if r.State != projectrunner.Running || !time.Now().Before(r.Preparation.Files.Deadline) {
				return fault.Conflict
			}
			if e = s.projects.ValidatePlanReview(c, actor, projectID, r.PlanID, r.ReviewID, auth); e != nil {
				return e
			}
			if e = s.checkWindowsConsumer(c, r.Scope); e != nil {
				return e
			}
		}
		f := r.Preparation.Files
		scopeSHA, _ := r.Scope.Digest()
		var ok bool
		e = s.db.Row(c, `SELECT EXISTS(SELECT 1 FROM release_service_instances i JOIN release_asset_reservations a ON a.asset_id=i.asset_id WHERE i.project_id=$1 AND i.unit_id=$2 AND i.asset_id=$3 AND i.runner_id=$4 AND i.lease_epoch=$5 AND i.revision=$6 AND NOT i.quarantined AND i.scope_sha256=$7 AND a.kind='windows-service' AND a.run_id=$8)`, projectID, r.UnitID, r.AssetID, f.Binding.RunnerID, f.Binding.LeaseEpoch, f.ExpectedRevision, scopeSHA, r.ID).Scan(&ok)
		if e != nil {
			return e
		}
		if !ok {
			return fault.Conflict
		}
		return fn(c, r)
	})
}

func (s *ServiceRunStore) MarkWindowsPrepared(ctx context.Context, r WindowsRun, p projectwindowsjob.PreparedExecution) error {
	if !s.db.InTransaction(ctx) || r.State != projectrunner.Running || r.Prepared != nil || p.Preparation != r.Preparation || p.Validate(r.Scope) != nil {
		return fault.Conflict
	}
	raw, _ := json.Marshal(p)
	if _, e := s.db.Exec(ctx, `UPDATE release_windows_runs SET prepared=$2,updated_at=now() WHERE id=$1`, r.ID, raw); e != nil {
		return e
	}
	return s.windowsAudit(ctx, r, r.ActorID, "running", "prepared")
}
func (s *ServiceRunStore) FinishWindows(ctx context.Context, actor string, r WindowsRun, m projectwindowsjob.ExecutionMessage, raw []byte) error {
	if !s.db.InTransaction(ctx) || m.Operation != nil || m.Type == projectwindowsjob.ExecutionRuntimeStream || m.Type == projectwindowsjob.OutputStream || r.Prepared == nil || *r.Prepared != m.Request {
		return fault.Conflict
	}
	receipt, e := projectwindowsjob.DecodeExecutionReceipt(raw, r.Scope, m)
	if e != nil {
		return e
	}
	if receipt.State != projectrunner.Succeeded && receipt.State != projectrunner.Failed {
		return fault.Conflict
	}
	current, config := "", ""
	if receipt.Current != nil {
		current = receipt.Current.ArtifactSHA256
		config = receipt.Current.ConfigSHA256
	}
	tag, e := s.db.Exec(ctx, `UPDATE release_service_instances SET revision=$4,current_artifact_sha256=$5,definition_sha256=$6,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND revision=$7 AND lease_epoch=$8 AND NOT quarantined AND ($9!='health_failed_restored' OR (current_artifact_sha256=$5 AND definition_sha256=$6))`, r.ProjectID, r.UnitID, r.AssetID, receipt.Revision, current, config, r.Preparation.Files.ExpectedRevision, r.Preparation.Files.Binding.LeaseEpoch, receipt.Reason)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return fault.Conflict
	}
	return s.terminalWindows(ctx, actor, r, receipt.State, receipt.Reason, raw)
}
func (s *ServiceRunStore) FinishWindowsEnvironment(ctx context.Context, r WindowsRun, q projectwindowsjob.PrepareRequest, raw []byte) error {
	if !s.db.InTransaction(ctx) || !r.Scope.EnvironmentOnly() || r.Prepared != nil || q.Query() != r.Preparation || r.State != projectrunner.Running {
		return fault.Conflict
	}
	if _, err := projectwindowsjob.DecodePreparedReceipt(raw, r.Scope, q); err != nil {
		return err
	}
	return s.terminalWindows(ctx, r.ActorID, r, projectrunner.Succeeded, "runtime_package_ready", raw)
}
func (s *ServiceRunStore) RecoverWindowsEnvironment(ctx context.Context, actor string, r WindowsRun, q projectwindowsjob.PreparationControl, raw []byte) error {
	if !s.db.InTransaction(ctx) || !r.Scope.EnvironmentOnly() || r.Prepared != nil || q.Type != projectwindowsjob.PreparationStatusStream || q.Query != r.Preparation {
		return fault.Conflict
	}
	rc, err := projectwindowsjob.DecodePreparationControlReceipt(raw, r.Scope, q)
	if err != nil {
		return err
	}
	if rc.Status.State != "ready" || rc.Status.ExecutionState != "" {
		return fault.Conflict
	}
	return s.terminalWindows(ctx, actor, r, projectrunner.Succeeded, "runtime_package_ready", raw)
}

func (s *ServiceRunStore) AbandonWindows(ctx context.Context, actor string, r WindowsRun, q projectwindowsjob.PreparationControl, raw []byte) error {
	if !s.db.InTransaction(ctx) || q.Query != r.Preparation || q.Type != projectwindowsjob.PreparationAbandonStream {
		return fault.Conflict
	}
	if _, e := projectwindowsjob.DecodePreparationControlReceipt(raw, r.Scope, q); e != nil {
		return e
	}
	return s.terminalWindows(ctx, actor, r, projectrunner.Cancelled, "expired_preparation_abandoned", raw)
}
func (s *ServiceRunStore) terminalWindows(ctx context.Context, actor string, r WindowsRun, state projectrunner.State, reason string, raw []byte) error {
	if _, e := s.db.Exec(ctx, `UPDATE release_windows_runs SET state=$2,reason=$3,receipt=$4,updated_at=now() WHERE id=$1`, r.ID, state, reason, raw); e != nil {
		return e
	}
	from := string(r.State)
	r.State = state
	return s.windowsAudit(ctx, r, actor, from, string(state))
}
func (s *ServiceRunStore) WindowsLost(ctx context.Context, r WindowsRun) error {
	return s.transaction(ctx, func(c context.Context) error {
		tag, e := s.db.Exec(c, `UPDATE release_windows_runs SET state='unknown',reason='dispatch_result_unknown',updated_at=now() WHERE project_id=$1 AND id=$2 AND state='running'`, r.ProjectID, r.ID)
		if e != nil || tag.RowsAffected() == 0 {
			return e
		}
		r.State = projectrunner.Unknown
		return s.windowsAudit(c, r, "", "running", "unknown")
	})
}

func (s *ServiceRunStore) ExpireWindows(ctx context.Context) error {
	rows, e := s.db.Rows(ctx, `SELECT project_id,id,is_op FROM (SELECT project_id,id,deadline,false AS is_op FROM release_windows_runs WHERE state='running' AND deadline<=statement_timestamp() UNION ALL SELECT project_id,id,deadline,true FROM release_windows_operations WHERE state='running' AND deadline<=statement_timestamp()) overdue ORDER BY deadline,id LIMIT 25`)
	if e != nil {
		return e
	}
	type overdue struct {
		WindowsRun
		operation bool
	}
	var expired []overdue
	for rows.Next() {
		var r overdue
		if e = rows.Scan(&r.ProjectID, &r.ID, &r.operation); e != nil {
			rows.Close()
			return e
		}
		expired = append(expired, r)
	}
	rows.Close()
	if e = rows.Err(); e != nil {
		return e
	}
	var all error
	for _, r := range expired {
		if r.operation {
			all = errors.Join(all, s.WindowsOperationLost(ctx, r.ProjectID, r.ID))
		} else {
			all = errors.Join(all, s.WindowsLost(ctx, r.WindowsRun))
		}
	}
	return all
}

func (s *ServiceRunStore) StopWindows(ctx context.Context, actor, projectID, id string, auth ReviewAuthorize) error {
	if !ValidID(id) || auth == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, projectID, false); e != nil {
			return e
		}
		r, e := s.loadWindows(c, projectID, id)
		if e != nil {
			return e
		}
		if r.ActorID != actor {
			return fault.Denied
		}
		if e = auth(c, actor, r.AssetID); e != nil {
			return e
		}
		if r.State != projectrunner.Running {
			return fault.Conflict
		}
		if _, e = s.db.Exec(c, `UPDATE release_windows_runs SET state='unknown',reason='cancel_requested_after_dispatch',updated_at=now() WHERE id=$1`, id); e != nil {
			return e
		}
		r.State = projectrunner.Unknown
		return s.windowsAudit(c, r, actor, "running", "cancel_requested")
	})
}
