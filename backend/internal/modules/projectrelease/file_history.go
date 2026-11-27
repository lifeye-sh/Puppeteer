package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

type FileEvent struct {
	Sequence  int       `json:"sequence"`
	FromState string    `json:"fromState"`
	ToState   string    `json:"toState"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"createdAt"`
}
type FileHistory struct {
	Items                        []FileRun
	Events                       []FileEvent
	Total                        int
	CanCreate, CanOperate, Owner bool
	CanRollback                  bool
	// PostgreSQL owns the queue deadline used to decide whether the run can start.
	Now time.Time
}

func (s *FileStore) History(ctx context.Context, actor, projectID, planID string, page int) (FileHistory, error) {
	out := FileHistory{Items: []FileRun{}, Events: []FileEvent{}}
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
	out.CanCreate = !plan.ConfigurationChanged && environmentAllowed(p, env, actor, "deploy") && (plan.Snapshot.Unit.Mode == "files" || plan.Snapshot.Unit.Mode == "docker-compose" && len(plan.Snapshot.Variables) == 0) && plan.Snapshot.Unit.TargetOS == "linux" && plan.Snapshot.Runtime != nil && plan.Snapshot.Runtime.Deployment != nil
	out.Owner = p.AccessRole == "owner"
	if iisMode(plan.Snapshot.Unit.Mode) {
		_, bindingErr := iisBinding(plan.Snapshot)
		out.CanCreate = !plan.ConfigurationChanged && environmentAllowed(p, env, actor, "deploy") && bindingErr == nil
	}
	out.CanOperate = environmentAllowed(p, env, actor, "operate")
	out.CanRollback = out.CanOperate && environmentAllowed(p, env, actor, "configure") && environmentAllowed(p, env, actor, "deploy")
	if err = s.db.Row(ctx, `SELECT clock_timestamp()`).Scan(&out.Now); err != nil {
		return out, err
	}
	if err = s.db.Row(ctx, `SELECT count(*) FROM release_file_runs WHERE project_id=$1 AND plan_id=$2`, projectID, planID).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT id FROM release_file_runs WHERE project_id=$1 AND plan_id=$2 ORDER BY created_at DESC,id DESC LIMIT 25 OFFSET $3`, projectID, planID, (page-1)*25)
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
func (s *FileStore) Detail(ctx context.Context, actor, projectID, id string) (FileHistory, error) {
	out := FileHistory{Items: []FileRun{}, Events: []FileEvent{}}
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
	rows, err := s.db.Rows(ctx, `SELECT from_state,to_state,reason,created_at FROM release_file_events WHERE run_id=$1 ORDER BY id`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var e FileEvent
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
func (s *FileStore) dbEnv(ctx context.Context, projectID, unitID string) (Environment, error) {
	var id string
	if err := s.db.Row(ctx, `SELECT environment_id FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID).Scan(&id); err != nil {
		return Environment{}, err
	}
	return s.projects.environment(ctx, projectID, id)
}
func (s *FileStore) expire(ctx context.Context, r FileRun, restore bool) error {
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
	if _, err := s.db.Exec(ctx, `UPDATE release_file_runs SET state=$3,reason=$4,ended_at=CASE WHEN state='queued' THEN clock_timestamp() ELSE $5::timestamptz END WHERE project_id=$1 AND id=$2`, r.ProjectID, r.ID, r.State, r.Reason, time.Now().UTC()); err != nil {
		return err
	}
	return s.event(ctx, r, "", from, "project.files.expired")
}

// ExpireBatch is a bounded convenience call. Background maintenance retains the
// cursor returned by ExpirePage, so failed or locked records cannot starve others.
func (s *FileStore) ExpireBatch(ctx context.Context) error {
	result, err := s.ExpirePage(ctx, FileExpiryCursor{})
	if err == nil && result.Failed > 0 {
		return fault.Conflict
	}
	return err
}
func (s *FileStore) QuarantineRestore(ctx context.Context) error {
	if !s.db.InTransaction(ctx) || s.audit == nil {
		return fault.Conflict
	}
	if _, err := s.db.Exec(ctx, `UPDATE release_file_instances SET quarantined=true,updated_at=now()`); err != nil {
		return err
	}
	rows, err := s.db.Rows(ctx, `SELECT project_id,id FROM release_file_runs WHERE state IN ('queued','running') ORDER BY id`)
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
	return nil
}
