package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

func (s *ServiceRunStore) CheckPreflight(ctx context.Context, actor, projectID, id string, target ServiceTarget, q projectservicejob.Request, authorize ReviewAuthorize, audit bool) error {
	if !ValidID(id) || authorize == nil || q.Validate(target.Scope) != nil {
		return fault.Invalid
	}
	return s.transaction(ctx, func(c context.Context) error {
		if _, e := s.projects.access(c, actor, projectID, true); e != nil {
			return e
		}
		r, e := s.load(c, projectID, id)
		if e != nil {
			return e
		}
		if r.ActorID != actor || r.State != projectrunner.Queued || r.Scope != target.Scope || r.requestID != q.Files.Binding.RequestID || r.stepID != q.Files.Binding.StepID || r.ID != q.Files.Binding.RunID || r.PlanID != q.Files.Binding.PlanID || r.SnapshotSHA256 != q.Files.Binding.PlanSHA256 {
			return fault.Conflict
		}
		if e = s.projects.ValidatePlanReview(c, actor, projectID, r.PlanID, r.ReviewID, authorize); e != nil {
			return e
		}
		plan, e := s.projects.ReleasePlan(c, actor, projectID, r.PlanID)
		if e != nil {
			return e
		}
		if e = servicePlan(plan, target); e != nil {
			return e
		}
		var revision, epoch int64
		var quarantine bool
		var now time.Time
		if e = s.db.Row(c, `SELECT revision,lease_epoch,quarantined,clock_timestamp() FROM release_service_instances WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3`, projectID, r.UnitID, r.AssetID).Scan(&revision, &epoch, &quarantine, &now); e != nil {
			return e
		}
		if quarantine || revision != q.Files.ExpectedRevision || epoch+1 != q.Files.Binding.LeaseEpoch || !now.Before(r.QueueUntil) || !time.Now().Before(q.Files.Deadline) {
			return fault.Conflict
		}
		if audit {
			return s.audit(c, ServiceAudit{ActorID: actor, ProjectID: projectID, RunID: id, Action: "project.services.preflighted"})
		}
		return nil
	})
}
