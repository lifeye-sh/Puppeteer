package projectrelease

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
)

type FileRollbackInput struct {
	IdempotencyKey string `json:"idempotencyKey"`
	UnitVersion    int64  `json:"unitVersion"`
}
type FileRollbackInfo struct {
	RunID           string `json:"runId"`
	UnitID          string `json:"unitId"`
	UnitVersion     int64  `json:"unitVersion"`
	CurrentRevision int64  `json:"currentRevision"`
	SourceRevision  int64  `json:"sourceRevision"`
	ArtifactVersion string `json:"artifactVersion"`
	ArtifactSHA256  string `json:"artifactSha256"`
}

func (s *Service) fileRollbackScope(ctx context.Context, actor, project, id string, authorize func(context.Context, string) error) (FileRun, ReleasePlanDetail, UnitRuntime, error) {
	var r FileRun
	var plan ReleasePlanDetail
	var runtime UnitRuntime
	if !ValidID(id) || authorize == nil {
		return r, plan, runtime, fault.Invalid
	}
	if e := s.editConfiguration(ctx, actor, project); e != nil {
		return r, plan, runtime, e
	}
	var e error
	r, e = (&FileStore{db: s.db}).load(ctx, project, id)
	if e != nil {
		return r, plan, runtime, e
	}
	if r.State != projectrunner.Succeeded || r.Receipt == nil || r.Request == nil {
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
	isIIS := iisMode(runtime.Unit.Mode)
	supported := isIIS && runtime.Unit.TargetOS == "windows" || (runtime.Unit.Mode == "files" || runtime.Unit.Mode == "docker-compose") && runtime.Unit.TargetOS == "linux"
	if plan.SnapshotSHA256 != r.SnapshotSHA256 || !supported || isIIS != (r.Request.IIS != nil) || plan.Snapshot.Unit.Mode != runtime.Unit.Mode || (runtime.Unit.Mode == "docker-compose") != (r.Request.Compose != nil) || plan.Snapshot.Runtime == nil || plan.Snapshot.Runtime.Deployment == nil || runtime.Config == nil || runtime.Config.Deployment == nil || runtime.Config.Deployment.Directory != plan.Snapshot.Runtime.Deployment.Directory {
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
func (s *Service) rollbackInstance(ctx context.Context, r FileRun) (int64, error) {
	var revision int64
	var quarantined bool
	var runner string
	e := s.db.Row(ctx, `SELECT revision,quarantined,runner_id FROM release_file_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 FOR UPDATE`, r.ProjectID, r.UnitID, r.AssetID).Scan(&revision, &quarantined, &runner)
	if e != nil {
		return 0, e
	}
	if quarantined || runner != r.Request.Binding.RunnerID || revision <= r.Receipt.Revision {
		return 0, fault.Conflict
	}
	var active bool
	e = s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_file_runs WHERE asset_id=$1 AND state IN ('queued','running','unknown'))`, r.AssetID).Scan(&active)
	if e != nil {
		return 0, e
	}
	if active {
		return 0, fault.Conflict
	}
	return revision, nil
}
func (s *Service) FileRollbackPreview(ctx context.Context, actor, project, id string, authorize func(context.Context, string) error) (FileRollbackInfo, error) {
	r, plan, runtime, e := s.fileRollbackScope(ctx, actor, project, id, authorize)
	if e != nil {
		return FileRollbackInfo{}, e
	}
	revision, e := s.rollbackInstance(ctx, r)
	if e != nil {
		return FileRollbackInfo{}, e
	}
	var artifactVersion string
	if e = s.db.Row(ctx, `SELECT version FROM release_artifacts WHERE project_id=$1 AND id=$2`, project, plan.Snapshot.Artifact.ArtifactID).Scan(&artifactVersion); e != nil {
		return FileRollbackInfo{}, e
	}
	return FileRollbackInfo{RunID: r.ID, UnitID: r.UnitID, UnitVersion: runtime.Unit.Version, CurrentRevision: revision, SourceRevision: r.Receipt.Revision, ArtifactVersion: artifactVersion, ArtifactSHA256: plan.Snapshot.Artifact.SHA256}, nil
}

// PrepareFileRollback creates a fresh plan using a previously successful fixed
// artifact and CURRENT environment configuration. It never executes a release
// or reuses historical approval. All configuration and audit changes are atomic.
func (s *Service) PrepareFileRollback(ctx context.Context, actor, project, id string, in FileRollbackInput, authorize func(context.Context, string) error) (ReleasePlanDetail, bool, error) {
	var out ReleasePlanDetail
	if !ValidID(in.IdempotencyKey) || in.UnitVersion < 1 {
		return out, false, fault.Invalid
	}
	r, old, runtime, e := s.fileRollbackScope(ctx, actor, project, id, authorize)
	if e != nil {
		return out, false, e
	}
	var existing, origin string
	var expected int64
	e = s.db.Row(ctx, `SELECT id,rollback_run_id,rollback_unit_version FROM release_plans WHERE project_id=$1 AND rollback_actor_id=$2 AND rollback_key=$3`, project, actor, in.IdempotencyKey).Scan(&existing, &origin, &expected)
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
	if _, e = s.rollbackInstance(ctx, r); e != nil {
		return out, false, e
	}
	version := in.UnitVersion
	if r.Request.Compose != nil || r.Request.IIS != nil {
		// Runtime deployments pin the health contract along with the artifact.
		// IIS scope is checked against the current local registration at start.
		runtime.Config.Deployment.Compose = old.Snapshot.Runtime.Deployment.Compose
		runtime.Config.Deployment.IIS = old.Snapshot.Runtime.Deployment.IIS
		runtime.Config.Health = old.Snapshot.Runtime.Health
		if e = s.SaveRuntime(ctx, actor, project, r.UnitID, RuntimeInput{Version: version, Config: runtime.Config}, false); e != nil {
			return out, false, e
		}
		version++
	}
	if e = s.SaveUnitArtifact(ctx, actor, project, r.UnitID, UnitArtifactInput{ArtifactID: old.Snapshot.Artifact.ArtifactID, SHA256: old.Snapshot.Artifact.SHA256, Version: version}, false); e != nil {
		return out, false, e
	}
	component, e := s.component(ctx, project, runtime.Unit.ComponentID)
	if e != nil {
		return out, false, e
	}
	environment, e := s.environment(ctx, project, runtime.Unit.EnvironmentID)
	if e != nil {
		return out, false, e
	}
	// The UUID name is fixed by the request. Same-key retries return the above row.
	out, e = s.CreateReleasePlan(ctx, actor, project, ReleasePlanInput{Name: "rollback-" + strings.ToLower(in.IdempotencyKey), UnitID: r.UnitID, ReleaseVersionID: old.ReleaseVersionID, ManifestSHA256: old.Snapshot.ManifestSHA256, UnitVersion: version + 1, ComponentVersion: component.Version, EnvironmentVersion: environment.Version}, authorize)
	if e != nil {
		return out, false, e
	}
	_, e = s.db.Exec(ctx, `UPDATE release_plans SET rollback_run_id=$3,rollback_actor_id=$4,rollback_key=$5,rollback_unit_version=$6 WHERE project_id=$1 AND id=$2`, project, out.ID, r.ID, actor, in.IdempotencyKey, in.UnitVersion)
	return out, e == nil, e
}
