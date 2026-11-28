package projectrelease

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
)

type ServiceRollbackInput struct {
	CurrentRevision int64  `json:"currentRevision,omitempty"`
	IdempotencyKey  string `json:"idempotencyKey"`
	UnitVersion     int64  `json:"unitVersion"`
}
type ServiceRollbackInfo struct {
	RunID           string `json:"runId"`
	UnitID          string `json:"unitId"`
	UnitVersion     int64  `json:"unitVersion"`
	CurrentRevision int64  `json:"currentRevision"`
	SourceRevision  int64  `json:"sourceRevision"`
	ArtifactVersion string `json:"artifactVersion"`
	ArtifactSHA256  string `json:"artifactSha256"`
}

func (s *Service) serviceRollbackScope(ctx context.Context, actor, project, id string, authorize func(context.Context, string) error) (ServiceRun, ReleasePlanDetail, UnitRuntime, error) {
	var r ServiceRun
	var plan ReleasePlanDetail
	var runtime UnitRuntime
	if !ValidID(id) || authorize == nil {
		return r, plan, runtime, fault.Invalid
	}
	if e := s.editConfiguration(ctx, actor, project); e != nil {
		return r, plan, runtime, e
	}
	var e error
	r, e = (&ServiceRunStore{db: s.db}).load(ctx, project, id)
	if e != nil {
		return r, plan, runtime, e
	}
	if r.Scope.EnvironmentOnly || r.State != projectrunner.Succeeded || r.Receipt == nil || r.Request == nil {
		return r, plan, runtime, fault.Conflict
	}
	if e = authorize(ctx, r.AssetID); e != nil {
		return r, plan, runtime, e
	}
	runtime, e = s.Runtime(ctx, actor, project, r.UnitID)
	if e != nil {
		return r, plan, runtime, e
	}
	for _, action := range []string{"configure", "deploy", "operate"} {
		if e = s.AuthorizeEnvironment(ctx, actor, project, runtime.Unit.EnvironmentID, action); e != nil {
			return r, plan, runtime, e
		}
	}
	plan, e = s.ReleasePlan(ctx, actor, project, r.PlanID)
	if e != nil {
		return r, plan, runtime, e
	}
	if plan.SnapshotSHA256 != r.SnapshotSHA256 || runtime.Unit.Mode != "systemd" || runtime.Unit.TargetOS != "linux" || plan.Snapshot.Unit.Mode != "systemd" || plan.Snapshot.Runtime == nil || plan.Snapshot.Runtime.Deployment == nil || runtime.Config == nil || runtime.Config.Deployment == nil || runtime.Config.Deployment.Directory != plan.Snapshot.Runtime.Deployment.Directory {
		return r, plan, runtime, fault.Conflict
	}
	current := runtime.Config.Deployment.Systemd
	if current == nil || current.Name != r.Scope.Name || current.User != r.Scope.User || current.Group != r.Scope.Group {
		return r, plan, runtime, fault.Conflict
	}
	if runtime.Unit.ComponentID != plan.Snapshot.Unit.ComponentID || runtime.Unit.EnvironmentID != plan.Snapshot.Unit.EnvironmentID || runtime.Unit.TargetArch != plan.Snapshot.Unit.TargetArch {
		return r, plan, runtime, fault.Conflict
	}
	var bound bool
	if e = s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_unit_targets WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3)`, project, r.UnitID, r.AssetID).Scan(&bound); e != nil {
		return r, plan, runtime, e
	}
	if !bound {
		return r, plan, runtime, fault.Conflict
	}
	return r, plan, runtime, nil
}
func (s *Service) serviceRollbackInstance(ctx context.Context, r ServiceRun) (int64, error) {
	var revision int64
	var quarantined bool
	var runner string
	e := s.db.Row(ctx, `SELECT revision,quarantined,runner_id FROM release_service_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 FOR UPDATE`, r.ProjectID, r.UnitID, r.AssetID).Scan(&revision, &quarantined, &runner)
	if e != nil {
		return 0, e
	}
	if quarantined || runner != r.Request.Files.Binding.RunnerID || revision <= r.Receipt.Revision {
		return 0, fault.Conflict
	}
	var active bool
	e = s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_asset_reservations WHERE asset_id=$1)`, r.AssetID).Scan(&active)
	if e != nil {
		return 0, e
	}
	if active {
		return 0, fault.Conflict
	}
	return revision, nil
}
func (s *Service) ServiceRollbackPreview(ctx context.Context, actor, project, id string, authorize func(context.Context, string) error) (ServiceRollbackInfo, error) {
	r, plan, runtime, e := s.serviceRollbackScope(ctx, actor, project, id, authorize)
	if e != nil {
		return ServiceRollbackInfo{}, e
	}
	revision, e := s.serviceRollbackInstance(ctx, r)
	if e != nil {
		return ServiceRollbackInfo{}, e
	}
	var artifactVersion string
	if e = s.db.Row(ctx, `SELECT version FROM release_artifacts WHERE project_id=$1 AND id=$2`, project, plan.Snapshot.Artifact.ArtifactID).Scan(&artifactVersion); e != nil {
		return ServiceRollbackInfo{}, e
	}
	return ServiceRollbackInfo{RunID: r.ID, UnitID: r.UnitID, UnitVersion: runtime.Unit.Version, CurrentRevision: revision, SourceRevision: r.Receipt.Revision, ArtifactVersion: artifactVersion, ArtifactSHA256: plan.Snapshot.Artifact.SHA256}, nil
}

// PrepareServiceRollback creates a fresh plan using a previously successful fixed
// artifact and CURRENT environment configuration. It never executes a release
// or reuses historical approval. All configuration and audit changes are atomic.
func (s *Service) PrepareServiceRollback(ctx context.Context, actor, project, id string, in ServiceRollbackInput, authorize func(context.Context, string) error) (ReleasePlanDetail, bool, error) {
	var out ReleasePlanDetail
	if !ValidID(in.IdempotencyKey) || in.UnitVersion < 1 {
		return out, false, fault.Invalid
	}
	r, old, runtime, e := s.serviceRollbackScope(ctx, actor, project, id, authorize)
	if e != nil {
		return out, false, e
	}
	var existing, origin string
	var expected int64
	e = s.db.Row(ctx, `SELECT id,coalesce(service_rollback_run_id::text,''),service_rollback_unit_version FROM release_plans WHERE project_id=$1 AND service_rollback_actor_id=$2 AND service_rollback_key=$3`, project, actor, in.IdempotencyKey).Scan(&existing, &origin, &expected)
	if e == nil {
		if !strings.EqualFold(origin, id) || expected != in.UnitVersion {
			return out, false, fault.Conflict
		}
		out, e = s.ReleasePlan(ctx, actor, project, existing)
		return out, false, e
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return out, false, e
	}
	if runtime.Unit.Version != in.UnitVersion {
		return out, false, fault.Conflict
	}
	if _, e = s.serviceRollbackInstance(ctx, r); e != nil {
		return out, false, e
	}
	out, e = s.buildServiceRollbackPlan(ctx, actor, project, runtime, old, in, authorize)
	if e != nil {
		return out, false, e
	}
	_, e = s.db.Exec(ctx, `UPDATE release_plans SET service_rollback_run_id=$3,service_rollback_actor_id=$4,service_rollback_key=$5,service_rollback_unit_version=$6 WHERE project_id=$1 AND id=$2`, project, out.ID, r.ID, actor, in.IdempotencyKey, in.UnitVersion)
	return out, e == nil, e
}
func (s *Service) buildServiceRollbackPlan(ctx context.Context, actor, project string, runtime UnitRuntime, old ReleasePlanDetail, in ServiceRollbackInput, authorize func(context.Context, string) error) (ReleasePlanDetail, error) {
	var out ReleasePlanDetail
	if e := s.SaveUnitArtifact(ctx, actor, project, runtime.Unit.ID, UnitArtifactInput{ArtifactID: old.Snapshot.Artifact.ArtifactID, SHA256: old.Snapshot.Artifact.SHA256, Version: in.UnitVersion}, false); e != nil {
		return out, e
	}
	component, e := s.component(ctx, project, runtime.Unit.ComponentID)
	if e != nil {
		return out, e
	}
	environment, e := s.environment(ctx, project, runtime.Unit.EnvironmentID)
	if e != nil {
		return out, e
	}
	// The UUID name is fixed by the request. Same-key retries return the above row.
	return s.CreateReleasePlan(ctx, actor, project, ReleasePlanInput{Name: "rollback-" + strings.ToLower(in.IdempotencyKey), UnitID: runtime.Unit.ID, ReleaseVersionID: old.ReleaseVersionID, ManifestSHA256: old.Snapshot.ManifestSHA256, UnitVersion: in.UnitVersion + 1, ComponentVersion: component.Version, EnvironmentVersion: environment.Version}, authorize)
}
