package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
)

func (s *Service) QuarantineTaskBindings(ctx context.Context) error {
	if !s.db.InTransaction(ctx) {
		return fault.Conflict
	}
	if _, err := s.db.Exec(ctx, `UPDATE release_task_occurrences SET state='unknown',finished_at=clock_timestamp() WHERE state='running'`); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `UPDATE release_task_bindings SET revoked=true,queued=false,next_at=NULL WHERE NOT revoked OR queued OR next_at IS NOT NULL`)
	return err
}
