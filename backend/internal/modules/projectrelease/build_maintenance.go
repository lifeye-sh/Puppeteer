package projectrelease

import "context"

type BuildCursor struct{ ProjectID, RunID string }
type BuildWork struct{ ProjectID, RunID, ActorID string }

// Read-only remote reconciliation candidates, never a submission queue.
func (s *Service) PendingBuilds(ctx context.Context, after BuildCursor) ([]BuildWork, BuildCursor, error) {
	project, id := after.ProjectID, after.RunID
	if project == "" {
		project = "00000000-0000-0000-0000-000000000000"
		id = project
	}
	rows, e := s.db.Rows(ctx, `SELECT project_id,id,actor_id FROM release_build_runs WHERE NOT quarantined AND state IN ('submitting','queued','running','unknown') AND updated_at<statement_timestamp()-interval '15 seconds' AND (project_id,id)>($1::uuid,$2::uuid) ORDER BY project_id,id LIMIT 5`, project, id)
	if e != nil {
		return nil, after, e
	}
	defer rows.Close()
	out := []BuildWork{}
	for rows.Next() {
		var v BuildWork
		if e = rows.Scan(&v.ProjectID, &v.RunID, &v.ActorID); e != nil {
			return nil, after, e
		}
		out = append(out, v)
		after = BuildCursor{v.ProjectID, v.RunID}
	}
	if len(out) < 5 {
		after = BuildCursor{}
	}
	return out, after, rows.Err()
}
