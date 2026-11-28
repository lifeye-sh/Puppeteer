package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"time"
)

const ProbeHistoryPageSize = 25

// Internal records only. The application must resolve current asset access and
// project an explicit public DTO inside the same caller-owned transaction.
type ProbeHistory struct {
	Items                []ProbeRun
	Total                int
	CanCreate, CanCancel bool
	Now                  time.Time
	Events               []ProbeEvent // populated only by Inspect
}

func (s *ProbeStore) historyAccess(ctx context.Context, actor, projectID string) (ProbeHistory, error) {
	out := ProbeHistory{Items: []ProbeRun{}}
	p, err := s.projects.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	out.CanCancel = p.AccessRole != "viewer"
	out.CanCreate = out.CanCancel && !p.Archived
	out.Now, err = s.now(ctx)
	return out, err
}

func (s *ProbeStore) History(ctx context.Context, actor, projectID, planID string, page int) (ProbeHistory, error) {
	if !ValidID(planID) || page < 1 || page > MaxProbeRuns/ProbeHistoryPageSize {
		return ProbeHistory{}, fault.Invalid
	}
	out, err := s.historyAccess(ctx, actor, projectID)
	if err != nil {
		return out, err
	}
	var exists string
	if err = s.db.Row(ctx, `SELECT id FROM release_plans WHERE project_id=$1 AND id=$2`, projectID, planID).Scan(&exists); err != nil {
		return out, err
	}
	if err = s.db.Row(ctx, `SELECT count(*) FROM release_probe_runs WHERE project_id=$1 AND plan_id=$2`, projectID, planID).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT id FROM release_probe_runs WHERE project_id=$1 AND plan_id=$2 ORDER BY created_at DESC,id DESC LIMIT $3 OFFSET $4`, projectID, planID, ProbeHistoryPageSize, (page-1)*ProbeHistoryPageSize)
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

// Inspect permits redacted cleanup views after asset revocation or archive.
// Execution continues to use Get, which requires current asset authorization.
func (s *ProbeStore) Inspect(ctx context.Context, actor, projectID, id string) (ProbeHistory, error) {
	if !ValidID(id) {
		return ProbeHistory{}, fault.Invalid
	}
	out, err := s.historyAccess(ctx, actor, projectID)
	if err != nil {
		return out, err
	}
	r, err := s.load(ctx, projectID, id)
	if err != nil {
		return out, err
	}
	out.Items = append(out.Items, r)
	out.Total = 1
	out.Events, err = s.probeEvents(ctx, r)
	return out, err
}
