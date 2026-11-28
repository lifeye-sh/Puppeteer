package session

import (
	"context"
	"errors"
	"puppeteer/backend/internal/modules/system"
	"puppeteer/backend/internal/platform/fault"
)

var ErrIdle = errors.New("session idle timeout")

// Activity is called only after input authorization and parsing, before forwarding
// accepted user input. Client timestamps, heartbeat, resize, remote output and
// observer traffic never extend this deadline. It cannot revive an expired lease.
func (s *Service) Activity(ctx context.Context, id string) error {
	return s.db.Within(ctx, func(c context.Context) error { return s.checkIdle(c, id, true) })
}

// Preserve the original input deadline when a fresh ticket restores an RDP
// connection. The caller validates the predecessor under this transaction.
func (s *Service) InheritActivity(ctx context.Context, id, previous string) error {
	tag, err := s.db.Exec(ctx, `UPDATE sessions AS current SET last_activity_at=prior.last_activity_at
 FROM sessions AS prior WHERE current.id=$1 AND prior.id=$2 AND current.state='connecting'
 AND current.auth_hash=prior.auth_hash AND prior.closed_at IS NOT NULL`, id, previous)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fault.Denied
	}
	return s.checkIdle(ctx, id, false)
}

func (s *Service) checkIdle(ctx context.Context, id string, touch bool) error {
	policy, e := system.New(s.db).SecurityConfiguration(ctx)
	if e != nil {
		return e
	}
	seconds := policy.Values.Int("access-max-idle-second")
	var alive, expired bool
	e = s.db.Row(ctx, `SELECT state IN ('connecting','connected') AND closed_at IS NULL AND NOT terminate_requested AND lease_expires_at>clock_timestamp() AND quota_epoch=(SELECT auth_epoch FROM instance_state WHERE singleton=1),
 $2::int>0 AND last_activity_at<=clock_timestamp()-make_interval(secs=>$2::int)
 FROM sessions WHERE id=$1 FOR UPDATE`, id, seconds).Scan(&alive, &expired)
	if e != nil {
		return e
	}
	if !alive {
		return fault.Denied
	}
	if expired {
		return ErrIdle
	}
	if touch {
		_, e = s.db.Exec(ctx, `UPDATE sessions SET last_activity_at=clock_timestamp() WHERE id=$1`, id)
	}
	return e
}
