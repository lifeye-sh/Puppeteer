package projectrelease

import (
	"context"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

func (s *FileStore) reconcileAccess(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) (FileRun, error) {
	var empty FileRun
	if _, err := s.projects.access(ctx, actor, projectID, true); err != nil {
		return empty, err
	}
	r, err := s.load(ctx, projectID, id)
	if err != nil {
		return empty, err
	}
	env, err := s.dbEnv(ctx, projectID, r.UnitID)
	if err != nil {
		return empty, err
	}
	if err = s.projects.AuthorizeEnvironment(ctx, actor, projectID, env.ID, "operate"); err != nil {
		return empty, err
	}
	if err = authorize(ctx, actor, r.AssetID); err != nil {
		return empty, err
	}
	if r.State != projectrunner.Unknown && r.State != projectrunner.Succeeded && r.State != projectrunner.Failed || r.Request == nil {
		return empty, fault.Conflict
	}
	return r, nil
}

// ReconciliationRequest checks current operate permission, not a historical
// deploy grant. Reading an old execution does not repeat its side effects.
func (s *FileStore) ReconciliationRequest(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) (FileRun, error) {
	var out FileRun
	if !ValidID(id) || authorize == nil {
		return out, fault.Invalid
	}
	err := s.transaction(ctx, func(c context.Context) error {
		var err error
		out, err = s.reconcileAccess(c, actor, projectID, id, authorize)
		return err
	})
	if err != nil {
		return FileRun{}, err
	}
	return out, nil
}

func (s *FileStore) CheckReconciliationTarget(ctx context.Context, actor, projectID, id string, target FileTarget, authorize ReviewAuthorize) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, err := s.reconcileAccess(c, actor, projectID, id, authorize)
		if err != nil {
			return err
		}
		return s.fileStatusTarget(c, actor, projectID, r, target)
	})
}

func (s *FileStore) fileStatusTarget(c context.Context, actor, projectID string, r FileRun, target FileTarget) error {
	plan, err := s.projects.ReleasePlan(c, actor, projectID, r.PlanID)
	if err != nil {
		return err
	}
	config := plan.Snapshot.Runtime
	if (r.Request.IIS != nil) != (target.IISScopeSHA256 != "") || r.Request.IIS != nil && r.Request.IIS.ScopeSHA256 != target.IISScopeSHA256 {
		return fault.Conflict
	}
	if (r.Request.Compose != nil) != target.Compose || config == nil || config.Deployment == nil || projectrunner.FileDirectoryDigest(config.Deployment.Directory) != target.DirectorySHA256 || r.Request.Binding.RunnerID != target.RunnerID || r.Request.Platform != target.Platform {
		return fault.Conflict
	}
	return nil
}

// ConfirmResult accepts only a receipt fetched by the authenticated internal
// status transport. HTTP clients cannot supply evidence or clear a reservation.
func (s *FileStore) ConfirmResult(ctx context.Context, actor, projectID, id string, raw []byte, authorize ReviewAuthorize) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, err := s.reconcileAccess(c, actor, projectID, id, authorize)
		if err != nil {
			return err
		}
		receipt, err := projectrunner.DecodeFileReceipt(raw, *r.Request)
		if err != nil {
			return err
		}
		canonical, _ := json.Marshal(receipt)
		if r.State == projectrunner.Succeeded || r.State == projectrunner.Failed {
			if r.Receipt == nil || *r.Receipt != receipt {
				return fault.Conflict
			}
			return nil
		}
		if err = s.validateRecovery(c, r, receipt); err != nil {
			return err
		}
		now := time.Now().UTC()
		if receipt.FinishedAt.After(now) || receipt.ConfirmedAt.After(now) {
			return fault.Conflict
		}
		tag, err := s.db.Exec(c, `UPDATE release_file_instances SET revision=$4,updated_at=now() WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND revision=$5 AND lease_epoch=$6 AND runner_id=$7 AND NOT quarantined`, projectID, r.UnitID, r.AssetID, receipt.Revision, r.Request.ExpectedRevision, r.Request.Binding.LeaseEpoch, r.Request.Binding.RunnerID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fault.Conflict
		}
		if _, err = s.db.Exec(c, `UPDATE release_file_runs SET state=$5,receipt=$3,ended_at=$4,reason=$6 WHERE project_id=$1 AND id=$2`, projectID, id, canonical, now, receipt.State, receipt.Reason); err != nil {
			return err
		}
		r.State, r.Reason = receipt.State, receipt.Reason
		action := "project.files.reconciled"
		if !receipt.ConfirmedAt.IsZero() {
			action = "project.files.activation_confirmed"
		}
		return s.event(c, r, actor, "unknown", action)
	})
}
