package projectrelease

import (
	"bytes"
	"context"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
)

func (s *ServiceRunStore) logsAccess(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) (ServiceRun, error) {
	r, e := s.reconcileAccess(ctx, actor, projectID, id, authorize)
	if e != nil {
		return r, e
	}
	if r.Scope.EnvironmentOnly || r.State != projectrunner.Succeeded && r.State != projectrunner.Failed || r.Receipt == nil {
		return r, fault.Conflict
	}
	var revision int64
	var definition, artifact, runner, scope string
	var quarantined, busy bool
	e = s.db.Row(ctx, `SELECT revision,definition_sha256,current_artifact_sha256,runner_id,scope_sha256,quarantined,EXISTS(SELECT 1 FROM release_asset_reservations WHERE asset_id=$3) FROM release_service_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3`, projectID, r.UnitID, r.AssetID).Scan(&revision, &definition, &artifact, &runner, &scope, &quarantined, &busy)
	if e != nil {
		return r, e
	}
	digest, _ := r.Scope.Digest()
	if quarantined || busy || revision != r.Receipt.Revision || definition != r.Receipt.DefinitionSHA256 || artifact != r.Receipt.CurrentArtifactSHA256 || runner != r.Request.Files.Binding.RunnerID || scope != digest {
		return r, fault.Conflict
	}
	return r, nil
}

func (s *ServiceRunStore) LogsRequest(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) (ServiceRun, error) {
	var r ServiceRun
	if !ValidID(id) || authorize == nil {
		return r, fault.Invalid
	}
	e := s.transaction(ctx, func(c context.Context) error {
		var e error
		r, e = s.logsAccess(c, actor, projectID, id, authorize)
		return e
	})
	if e != nil {
		return ServiceRun{}, e
	}
	return r, nil
}

func (s *ServiceRunStore) CheckLogsTarget(ctx context.Context, actor, projectID, id string, t ServiceTarget, authorize ReviewAuthorize) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, e := s.logsAccess(c, actor, projectID, id, authorize)
		if e != nil {
			return e
		}
		if r.Scope != t.Scope || r.Request.Files.Binding.RunnerID != t.RunnerID || r.Request.Files.Platform != t.Platform {
			return fault.Conflict
		}
		return nil
	})
}

// AuthorizeLogsResult repeats current authorization and instance matching before
// auditing the read. No log content or environment value enters the database.
func (s *ServiceRunStore) AuthorizeLogsResult(ctx context.Context, actor, projectID, id string, result projectservicejob.Receipt, authorize ReviewAuthorize) error {
	return s.authorizeObservation(ctx, actor, projectID, id, result, authorize, "project.services.logs_viewed")
}
func (s *ServiceRunStore) AuthorizeRuntimeResult(ctx context.Context, actor, projectID, id string, result projectservicejob.Receipt, authorize ReviewAuthorize) error {
	return s.authorizeObservation(ctx, actor, projectID, id, result, authorize, "project.services.runtime_viewed")
}
func (s *ServiceRunStore) authorizeObservation(ctx context.Context, actor, projectID, id string, result projectservicejob.Receipt, authorize ReviewAuthorize, action string) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, e := s.logsAccess(c, actor, projectID, id, authorize)
		if e != nil {
			return e
		}
		old, _ := json.Marshal(r.Receipt)
		actual, _ := json.Marshal(result)
		if !bytes.Equal(old, actual) {
			return fault.Conflict
		}
		return s.audit(c, ServiceAudit{ActorID: actor, ProjectID: projectID, RunID: id, Action: action})
	})
}
