package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

type ServiceEvent struct {
	Sequence  int       `json:"sequence"`
	FromState string    `json:"fromState"`
	ToState   string    `json:"toState"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"createdAt"`
}
type ServiceHistory struct {
	Items                        []ServiceRun
	Events                       []ServiceEvent
	Total                        int
	CanCreate, CanOperate, Owner bool
	CanRollback                  bool
	Now                          time.Time
}

func (s *ServiceRunStore) History(ctx context.Context, actor, projectID, planID string, page int) (ServiceHistory, error) {
	out := ServiceHistory{Items: []ServiceRun{}, Events: []ServiceEvent{}}
	if !ValidID(planID) || page < 1 || page > 40 {
		return out, fault.Invalid
	}
	p, err := s.projects.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	plan, err := s.projects.ReleasePlan(ctx, actor, projectID, planID)
	if err != nil {
		return out, err
	}
	env, err := s.projects.environment(ctx, projectID, plan.Snapshot.Environment.ID)
	if err != nil {
		return out, err
	}
	out.CanCreate = !plan.ConfigurationChanged && environmentAllowed(p, env, actor, "deploy") && plan.Snapshot.Unit.Mode == "systemd" && plan.Snapshot.Unit.TargetOS == "linux" && plan.Snapshot.Runtime != nil && plan.Snapshot.Runtime.Deployment != nil
	out.Owner = p.AccessRole == "owner"
	out.CanOperate = environmentAllowed(p, env, actor, "operate")
	out.CanRollback = out.CanOperate && environmentAllowed(p, env, actor, "configure") && environmentAllowed(p, env, actor, "deploy")
	if err = s.db.Row(ctx, `SELECT clock_timestamp()`).Scan(&out.Now); err != nil {
		return out, err
	}
	if err = s.db.Row(ctx, `SELECT count(*) FROM release_service_runs WHERE project_id=$1 AND plan_id=$2`, projectID, planID).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT id FROM release_service_runs WHERE project_id=$1 AND plan_id=$2 ORDER BY created_at DESC,id DESC LIMIT 25 OFFSET $3`, projectID, planID, (page-1)*25)
	if err != nil {
		return out, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return out, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	for _, id := range ids {
		r, e := s.load(ctx, projectID, id)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, r)
	}
	return out, nil
}
func (s *ServiceRunStore) Detail(ctx context.Context, actor, projectID, id string) (ServiceHistory, error) {
	out := ServiceHistory{Items: []ServiceRun{}, Events: []ServiceEvent{}}
	if !ValidID(id) {
		return out, fault.Invalid
	}
	p, err := s.projects.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	r, err := s.load(ctx, projectID, id)
	if err != nil {
		return out, err
	}
	env, err := s.dbEnv(ctx, projectID, r.UnitID)
	if err != nil {
		return out, err
	}
	out.CanCreate = environmentAllowed(p, env, actor, "deploy")
	out.CanOperate = environmentAllowed(p, env, actor, "operate")
	out.CanRollback = out.CanOperate && environmentAllowed(p, env, actor, "configure") && environmentAllowed(p, env, actor, "deploy")
	out.Owner = p.AccessRole == "owner"
	out.Items = append(out.Items, r)
	out.Total = 1
	if err = s.db.Row(ctx, `SELECT clock_timestamp()`).Scan(&out.Now); err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT from_state,to_state,reason,created_at FROM release_service_events WHERE run_id=$1 ORDER BY id`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var e ServiceEvent
		e.Sequence = len(out.Events) + 1
		if err = rows.Scan(&e.FromState, &e.ToState, &e.Reason, &e.CreatedAt); err != nil {
			return out, err
		}
		out.Events = append(out.Events, e)
		if len(out.Events) > 4 {
			return out, fault.Conflict
		}
	}
	return out, rows.Err()
}
func (s *ServiceRunStore) dbEnv(ctx context.Context, projectID, unitID string) (Environment, error) {
	var id string
	if err := s.db.Row(ctx, `SELECT environment_id FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID).Scan(&id); err != nil {
		return Environment{}, err
	}
	return s.projects.environment(ctx, projectID, id)
}
func (s *ServiceRunStore) expire(ctx context.Context, r ServiceRun, restore bool) error {
	from := string(r.State)
	switch r.State {
	case projectrunner.Queued:
		r.State = projectrunner.Cancelled
		r.Reason = "queue_expired"
	case projectrunner.Running:
		r.State = projectrunner.Unknown
		r.Reason = "dispatch_result_unknown"
	default:
		return nil
	}
	if restore {
		r.Reason = "restored_requires_review"
	}
	if _, err := s.db.Exec(ctx, `UPDATE release_service_runs SET state=$3,reason=$4,ended_at=clock_timestamp() WHERE project_id=$1 AND id=$2`, r.ProjectID, r.ID, r.State, r.Reason); err != nil {
		return err
	}
	return s.event(ctx, r, "", from, "project.services.expired")
}

// ExpireBatch is a bounded convenience call. Background maintenance retains the
// cursor returned by ExpirePage, so failed or locked records cannot starve others.
func (s *ServiceRunStore) ExpireBatch(ctx context.Context) error {
	result, err := s.ExpirePage(ctx, ServiceExpiryCursor{})
	if err == nil && result.Failed > 0 {
		return fault.Conflict
	}
	return err
}
func (s *ServiceRunStore) QuarantineRestore(ctx context.Context) error {
	if !s.db.InTransaction(ctx) || s.audit == nil {
		return fault.Conflict
	}
	if _, err := s.db.Exec(ctx, `UPDATE release_service_instances SET quarantined=true,updated_at=now()`); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE release_file_operations SET state='unknown',reason='restored_requires_review' WHERE state IN ('running','unknown')`); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE release_windows_operations SET state='unknown',reason='restored_requires_review' WHERE state IN ('running','unknown')`); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE release_windows_runs SET state='unknown',reason='restored_requires_review',updated_at=now() WHERE state='running'`); err != nil {
		return err
	}
	rows, err := s.db.Rows(ctx, `SELECT project_id,id FROM release_service_runs WHERE state IN ('queued','running') ORDER BY id`)
	if err != nil {
		return err
	}
	type key struct{ project, id string }
	keys := []key{}
	for rows.Next() {
		var k key
		if err = rows.Scan(&k.project, &k.id); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, k)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, k := range keys {
		r, e := s.load(ctx, k.project, k.id)
		if e != nil {
			return e
		}
		if e = s.expire(ctx, r, true); e != nil {
			return e
		}
	}
	return s.quarantineOperations(ctx)
}
