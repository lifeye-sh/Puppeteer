package projectrelease

import (
	"bytes"
	"context"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
)

func (s *ServiceRunStore) reconcileAccess(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) (ServiceRun, error) {
	var empty ServiceRun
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
func (s *ServiceRunStore) ReconciliationRequest(ctx context.Context, actor, projectID, id string, authorize ReviewAuthorize) (ServiceRun, error) {
	var out ServiceRun
	if !ValidID(id) || authorize == nil {
		return out, fault.Invalid
	}
	err := s.transaction(ctx, func(c context.Context) error {
		var err error
		out, err = s.reconcileAccess(c, actor, projectID, id, authorize)
		return err
	})
	if err != nil {
		return ServiceRun{}, err
	}
	return out, nil
}

func (s *ServiceRunStore) CheckReconciliationTarget(ctx context.Context, actor, projectID, id string, target ServiceTarget, authorize ReviewAuthorize) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, err := s.reconcileAccess(c, actor, projectID, id, authorize)
		if err != nil {
			return err
		}
		if r.Scope != target.Scope || r.Request.Files.Binding.RunnerID != target.RunnerID || r.Request.Files.Platform != target.Platform {
			return fault.Conflict
		}
		var quarantined bool
		if err = s.db.Row(c, `SELECT quarantined FROM release_service_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3`, projectID, r.UnitID, r.AssetID).Scan(&quarantined); err != nil {
			return err
		}
		if quarantined {
			return fault.Conflict
		}

		return nil
	})
}

// ConfirmResult accepts only a receipt fetched by the authenticated internal
// status transport. HTTP clients cannot supply evidence or clear a reservation.
func (s *ServiceRunStore) ConfirmResult(ctx context.Context, actor, projectID, id string, raw []byte, authorize ReviewAuthorize) error {
	if !ValidID(id) || authorize == nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		r, err := s.reconcileAccess(c, actor, projectID, id, authorize)
		if err != nil {
			return err
		}
		receipt, err := projectservicejob.DecodeReceipt(raw, r.Scope, *r.Request)
		if err != nil {
			return err
		}
		if r.State == projectrunner.Succeeded || r.State == projectrunner.Failed {
			old, _ := json.Marshal(r.Receipt)
			got, _ := json.Marshal(receipt)
			if !bytes.Equal(old, got) {
				return fault.Conflict
			}
			return nil
		}
		return s.finish(c, actor, r, raw, true)
	})
}
