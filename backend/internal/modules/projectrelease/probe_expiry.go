package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
)

const MaxProbeExpiryPage = 100

// ProbeExpiryCursor contains only internal IDs. It is not a user listing DTO or
// an authorization grant. A zero cursor starts a new scan; no offset pagination.
type ProbeExpiryCursor struct{ ProjectID, RunID string }

// ExpiredProbeRuns uses the database clock and returns a bounded page of due
// candidates. Each mutation must still lock and recheck state and deadlines.
// Continuing past a failed/locked record prevents one poison record from
// starving later candidates. Start again at zero after the last page.
func (s *ProbeStore) ExpiredProbeRuns(ctx context.Context, after ProbeExpiryCursor, limit int) ([]ProbeExpiryCursor, error) {
	if s.db.InTransaction(ctx) {
		return nil, fault.Conflict
	}
	if limit < 1 || limit > MaxProbeExpiryPage || ((after.ProjectID != "" || after.RunID != "") && (!ValidID(after.ProjectID) || !ValidID(after.RunID))) {
		return nil, fault.Invalid
	}
	project, run := after.ProjectID, after.RunID
	if project == "" {
		project = "00000000-0000-0000-0000-000000000000"
		run = project
	}
	rows, err := s.db.Rows(ctx, `SELECT t.project_id,t.run_id FROM release_probe_steps t JOIN release_probe_runs r ON r.id=t.run_id WHERE t.state IN ('queued','running') AND (t.project_id,t.run_id)>($1::uuid,$2::uuid) AND ((t.state='queued' AND r.queue_until<=statement_timestamp()) OR (t.state='running' AND t.deadline<=statement_timestamp())) ORDER BY t.project_id,t.run_id LIMIT $3`, project, run, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProbeExpiryCursor{}
	for rows.Next() {
		var key ProbeExpiryCursor
		if err = rows.Scan(&key.ProjectID, &key.RunID); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}
