package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

// FileRuntimeRequest verifies live access and the latest confirmed instance
// revision. A read cannot reconcile an uncertain execution or clear a lock.
func (s *FileStore) FileRuntimeRequest(ctx context.Context, actor, project, id, mode string, target *FileTarget, evidence *projectrunner.FileReceipt, authorize ReviewAuthorize) (FileRun, error) {
	var run FileRun
	if !ValidID(id) || authorize == nil {
		return run, fault.Invalid
	}
	err := s.transaction(ctx, func(c context.Context) error {
		var err error
		run, err = s.reconcileAccess(c, actor, project, id, authorize)
		if err != nil {
			return err
		}
		if run.Receipt == nil || !(mode == "compose" && run.Request.Compose != nil || mode == "iis" && run.Request.IIS != nil) {
			return fault.Conflict
		}
		if target != nil {
			if err = s.fileStatusTarget(c, actor, project, run, *target); err != nil {
				return err
			}
		}
		var current bool
		if err = s.db.Row(c, `SELECT EXISTS(SELECT 1 FROM release_file_instances i WHERE i.project_id=$1 AND i.unit_id=$2 AND i.asset_id=$3 AND i.runner_id=$4 AND i.revision=$5 AND NOT i.quarantined AND EXISTS(SELECT 1 FROM release_unit_targets t WHERE t.project_id=i.project_id AND t.unit_id=i.unit_id AND t.asset_id=i.asset_id) AND NOT EXISTS(SELECT 1 FROM release_asset_reservations x WHERE x.asset_id=i.asset_id))`, project, run.UnitID, run.AssetID, run.Request.Binding.RunnerID, run.Receipt.Revision).Scan(&current); err != nil {
			return err
		}
		if !current {
			return fault.Conflict
		}
		if evidence != nil {
			if *run.Receipt != *evidence {
				return fault.Conflict
			}
			return s.audit(c, FileAudit{ActorID: actor, ProjectID: project, RunID: id, Action: "project." + mode + ".runtime_verified", FromState: string(run.State), ToState: string(run.State)})
		}
		return nil
	})
	if err != nil {
		return FileRun{}, err
	}
	return run, nil
}
