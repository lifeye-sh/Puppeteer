package projectrelease

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

type windowsRollbackSource struct {
	run     WindowsRun
	runtime UnitRuntime
	plan    ReleasePlanDetail
	info    ServiceRollbackInfo
}

func (s *Service) windowsRollbackSource(ctx context.Context, actor, project, id string, authorize func(context.Context, string) error) (source windowsRollbackSource, err error) {
	if !ValidID(id) || authorize == nil {
		return source, fault.Invalid
	}
	if err = s.editConfiguration(ctx, actor, project); err != nil {
		return source, err
	}
	run, err := (&ServiceRunStore{db: s.db}).loadWindows(ctx, project, id)
	if err != nil {
		return source, err
	}
	if run.State != projectrunner.Succeeded || run.Scope.EnvironmentOnly() || run.Prepared == nil {
		return source, fault.Conflict
	}
	if err = authorize(ctx, run.AssetID); err != nil {
		return source, err
	}
	rt, err := s.Runtime(ctx, actor, project, run.UnitID)
	if err != nil {
		return source, err
	}
	for _, action := range []string{"configure", "deploy", "operate"} {
		if err = s.AuthorizeEnvironment(ctx, actor, project, rt.Unit.EnvironmentID, action); err != nil {
			return source, err
		}
	}
	plan, err := s.ReleasePlan(ctx, actor, project, run.PlanID)
	if err != nil {
		return source, err
	}
	f := run.Preparation.Files
	if rt.Unit.Mode != "windows-service" || rt.Unit.TargetOS != "windows" || rt.Unit.TargetArch != f.Platform.Architecture || rt.Unit.ComponentID != plan.Snapshot.Unit.ComponentID || rt.Unit.EnvironmentID != plan.Snapshot.Unit.EnvironmentID || plan.SnapshotSHA256 != f.Binding.PlanSHA256 || plan.Snapshot.Artifact.SHA256 != f.ArtifactSHA256 || rt.Config == nil || rt.Config.Deployment == nil || rt.Config.Deployment.Directory != run.Scope.PublicationRoot {
		return source, fault.Conflict
	}
	w := rt.Config.Deployment.WindowsService
	if w == nil || w.RuntimeConsumerUnit != "" || w.Name != run.Scope.Name || w.Account != run.Scope.Account || (w.Hosting == "wrapper") != (run.Scope.NativeExecutable == "") {
		return source, fault.Conflict
	}
	scopeSHA, _ := run.Scope.Digest()
	var proved bool
	err = s.db.Row(ctx, `SELECT EXISTS (
   SELECT 1 FROM release_windows_runs r JOIN release_unit_targets t ON t.project_id=r.project_id AND t.unit_id=r.unit_id AND t.asset_id=r.asset_id
   WHERE r.id=$1 AND r.project_id=$2 AND r.receipt->>'state'='succeeded' AND r.receipt->>'scopeSha256'=$3
     AND r.receipt->'binding'=r.preparation->'files'->'binding'
     AND (r.receipt->>'revision')::bigint=$4 AND r.receipt->'current'=r.receipt->'installed'
     AND r.receipt->'current'->>'attemptId'=$5 AND r.receipt->'current'->>'artifactSha256'=$6
     AND r.receipt->'current'->>'configSha256'=r.prepared->>'configSha256'
     AND r.receipt->'current'->>'manifestSha256'=r.prepared->>'manifestSha256')`, id, project, scopeSHA, f.ExpectedRevision+1, f.Binding.RequestID, f.ArtifactSHA256).Scan(&proved)
	if err != nil {
		return source, err
	}
	if !proved {
		return source, fault.Conflict
	}
	source = windowsRollbackSource{run: run, runtime: rt, plan: plan, info: ServiceRollbackInfo{RunID: run.ID, UnitID: run.UnitID, UnitVersion: rt.Unit.Version, SourceRevision: f.ExpectedRevision + 1, ArtifactSHA256: f.ArtifactSHA256}}
	err = s.db.Row(ctx, `SELECT version FROM release_artifacts WHERE id=$1 AND project_id=$2 AND sha256=$3`, plan.Snapshot.Artifact.ArtifactID, project, f.ArtifactSHA256).Scan(&source.info.ArtifactVersion)
	return source, err
}
func (s *Service) windowsRollbackRevision(ctx context.Context, source windowsRollbackSource) (int64, error) {
	r := source.run
	scopeSHA, _ := r.Scope.Digest()
	var revision int64
	err := s.db.Row(ctx, `SELECT revision FROM release_service_instances i
 WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND scope_sha256=$4 AND runner_id=$5 AND revision>$6
 AND NOT quarantined AND NOT EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id)
 FOR UPDATE`, r.ProjectID, r.UnitID, r.AssetID, scopeSHA, r.Scope.Owner.RunnerID, source.info.SourceRevision).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fault.Conflict
	}
	return revision, err
}
func (s *Service) WindowsRollbackPreview(ctx context.Context, actor, project, id string, authorize func(context.Context, string) error) (ServiceRollbackInfo, error) {
	source, err := s.windowsRollbackSource(ctx, actor, project, id, authorize)
	if err != nil {
		return ServiceRollbackInfo{}, err
	}
	source.info.CurrentRevision, err = s.windowsRollbackRevision(ctx, source)
	return source.info, err
}
func (s *Service) PrepareWindowsRollback(ctx context.Context, actor, project, id string, in ServiceRollbackInput, authorize func(context.Context, string) error) (ReleasePlanDetail, bool, error) {
	var out ReleasePlanDetail
	if !ValidID(in.IdempotencyKey) || in.UnitVersion < 1 || in.CurrentRevision < 1 {
		return out, false, fault.Invalid
	}
	source, err := s.windowsRollbackSource(ctx, actor, project, id, authorize)
	if err != nil {
		return out, false, err
	}
	var existing, origin string
	var revision, version int64
	err = s.db.Row(ctx, `SELECT id,coalesce(windows_rollback_run_id::text,''),coalesce(windows_rollback_revision,0),service_rollback_unit_version FROM release_plans WHERE project_id=$1 AND service_rollback_actor_id=$2 AND service_rollback_key=$3`, project, actor, in.IdempotencyKey).Scan(&existing, &origin, &revision, &version)
	if err == nil {
		if !strings.EqualFold(origin, id) || version != in.UnitVersion || revision != in.CurrentRevision {
			return out, false, fault.Conflict
		}
		out, err = s.ReleasePlan(ctx, actor, project, existing)
		return out, false, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, false, err
	}
	revision, err = s.windowsRollbackRevision(ctx, source)
	if err != nil {
		return out, false, err
	}
	if revision != in.CurrentRevision || source.info.UnitVersion != in.UnitVersion {
		return out, false, fault.Conflict
	}
	out, err = s.buildServiceRollbackPlan(ctx, actor, project, source.runtime, source.plan, in, authorize)
	if err != nil {
		return out, false, err
	}
	_, err = s.db.Exec(ctx, `UPDATE release_plans SET windows_rollback_run_id=$3,windows_rollback_revision=$4,service_rollback_actor_id=$5,service_rollback_key=$6,service_rollback_unit_version=$7 WHERE project_id=$1 AND id=$2`, project, out.ID, source.run.ID, revision, actor, in.IdempotencyKey, in.UnitVersion)
	return out, err == nil, err
}
