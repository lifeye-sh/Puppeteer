package projectrelease

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"time"
)

type ServiceExpiryCursor struct{ ProjectID, RunID string }
type ServiceExpiryResult struct {
	Next                               ServiceExpiryCursor
	Examined, Changed, Skipped, Failed int
}

func (s *ServiceRunStore) ExpirePage(ctx context.Context, after ServiceExpiryCursor) (ServiceExpiryResult, error) {
	out := ServiceExpiryResult{Next: after}
	if s.db.InTransaction(ctx) || s.audit == nil {
		return out, fault.Conflict
	}
	if (after.ProjectID != "" || after.RunID != "") && (!ValidID(after.ProjectID) || !ValidID(after.RunID)) {
		return out, fault.Invalid
	}
	project, run := after.ProjectID, after.RunID
	if project == "" {
		project = "00000000-0000-0000-0000-000000000000"
		run = project
	}
	rows, err := s.db.Rows(ctx, `SELECT project_id,id FROM release_service_runs WHERE state IN ('queued','running') AND (project_id,id)>($1::uuid,$2::uuid) AND ((state='queued' AND queue_until<=statement_timestamp()) OR (state='running' AND deadline<=$3::timestamptz)) ORDER BY project_id,id LIMIT 25`, project, run, time.Now().UTC())
	if err != nil {
		return out, err
	}
	keys := []ServiceExpiryCursor{}
	for rows.Next() {
		var key ServiceExpiryCursor
		if err = rows.Scan(&key.ProjectID, &key.RunID); err != nil {
			rows.Close()
			return out, err
		}
		keys = append(keys, key)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	for _, key := range keys {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		changed := false
		err = s.transaction(ctx, func(c context.Context) error {
			var id string
			e := s.db.Row(c, `SELECT id FROM release_service_runs WHERE project_id=$1 AND id=$2 AND ((state='queued' AND queue_until<=statement_timestamp()) OR (state='running' AND deadline<=$3::timestamptz)) FOR UPDATE SKIP LOCKED`, key.ProjectID, key.RunID, time.Now().UTC()).Scan(&id)
			if errors.Is(e, pgx.ErrNoRows) {
				return nil
			}
			if e != nil {
				return e
			}
			r, e := s.load(c, key.ProjectID, key.RunID)
			if e != nil {
				return e
			}
			if e = s.expire(c, r, false); e != nil {
				return e
			}
			changed = true
			return nil
		})
		out.Examined++
		out.Next = key
		switch {
		case err != nil:
			out.Failed++
		case changed:
			out.Changed++
		default:
			out.Skipped++
		}
	}
	if len(keys) < 25 {
		out.Next = ServiceExpiryCursor{}
	}
	return out, ctx.Err()
}
