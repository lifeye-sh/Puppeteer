package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

// A live runtime query is valid only for the latest immutable execution on an
// unreserved, non-quarantined instance. The application repeats this guard
// around the Agent round trip and the Agent independently locks its journal.
func (s *ServiceRunStore) WindowsRuntimeRun(ctx context.Context, actor, projectID, id string, auth ReviewAuthorize) (WindowsRun, error) {
	return s.windowsOperationSource(ctx, actor, projectID, id, "", auth)
}
func (s *ServiceRunStore) windowsOperationSource(ctx context.Context, actor, projectID, id, reservation string, auth ReviewAuthorize) (WindowsRun, error) {
	var out WindowsRun
	if !ValidID(id) || auth == nil {
		return out, fault.Invalid
	}
	if _, e := s.projects.access(ctx, actor, projectID, true); e != nil {
		return out, e
	}
	r, e := s.loadWindows(ctx, projectID, id)
	if e != nil {
		return out, e
	}
	if r.Scope.EnvironmentOnly() || r.Prepared == nil || r.State != projectrunner.Succeeded && r.State != projectrunner.Failed {
		return out, fault.Conflict
	}
	env, e := s.dbEnv(ctx, projectID, r.UnitID)
	if e != nil {
		return out, e
	}
	if e = s.projects.AuthorizeEnvironment(ctx, actor, projectID, env.ID, "operate"); e != nil {
		return out, e
	}
	if e = auth(ctx, actor, r.AssetID); e != nil {
		return out, e
	}
	scopeSHA, _ := r.Scope.Digest()
	var ok bool
	e = s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_service_instances i WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND scope_sha256=$4 AND runner_id=$5 AND revision=$6 AND NOT quarantined AND NOT EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id AND a.run_id::text!=$7)
    AND EXISTS(SELECT 1 FROM release_unit_targets t WHERE t.project_id=i.project_id AND t.unit_id=i.unit_id AND t.asset_id=i.asset_id)
    AND EXISTS(SELECT 1 FROM release_windows_runs r WHERE r.id=$8 AND coalesce(i.current_artifact_sha256,'')=coalesce(r.receipt->'current'->>'artifactSha256','') AND coalesce(i.definition_sha256,'')=coalesce(r.receipt->'current'->>'configSha256','')))`, projectID, r.UnitID, r.AssetID, scopeSHA, r.Preparation.Files.Binding.RunnerID, r.Preparation.Files.ExpectedRevision+1, reservation, r.ID).Scan(&ok)
	if e != nil {
		return out, e
	}
	if !ok {
		return out, fault.Conflict
	}
	return r, nil
}
