package connectivity

import (
	"context"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"time"
)

// ControlAgentWindowsPreparation supports read-only status and explicitly
// authorized abandonment of an expired, never-executed preparation. Callers
// retain their durable asset reservation until this result is committed.
func (s *Service) ControlAgentWindowsPreparation(ctx context.Context, t AgentWindowsPreparationTarget, q projectwindowsjob.PreparationControl, authorize func(context.Context) error) ([]byte, error) {
	digest, err := t.Scope.Digest()
	if err != nil || authorize == nil || q.Validate() != nil || q.Query.Validate(t.Scope) != nil || q.ScopeSHA256 != digest || q.ConnectionEpoch != t.ConnectionEpoch || q.Query.Files.Platform != t.Capability.Platform {
		return nil, fault.Denied
	}
	guard := func(c context.Context) error {
		if err := c.Err(); err != nil {
			return err
		}
		if err := q.Fresh(time.Now().UTC()); err != nil {
			return err
		}
		if err := s.CheckAgentWindowsPreparation(c, t); err != nil {
			return err
		}
		s.agents.mu.Lock()
		ch := s.agents.active[t.AgentID]
		supported := ch != nil && ch.epoch == t.ConnectionEpoch && ch.windowsPreparationRecovery
		s.agents.mu.Unlock()
		if !supported {
			return projectrunner.ErrUnsupported
		}
		return authorize(c)
	}
	if err = guard(ctx); err != nil {
		return nil, err
	}
	s.agents.mu.Lock()
	ch := s.agents.active[t.AgentID]
	s.agents.mu.Unlock()
	if ch == nil || ch.epoch != t.ConnectionEpoch {
		return nil, ErrAgentOffline
	}
	select {
	case ch.fileSlots <- struct{}{}:
		defer func() { <-ch.fileSlots }()
	default:
		return nil, fault.Conflict
	}
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	_ = stream.SetDeadline(q.Deadline)
	stop := context.AfterFunc(life, func() { _ = stream.SetDeadline(time.Now()); stream.Close() })
	defer stop()
	if err = guard(life); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-ticker.C:
				check, finish := context.WithTimeout(life, time.Second)
				err := guard(check)
				finish()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	if err = projectrunner.WriteProbeFrame(stream, q); err != nil {
		return nil, err
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return nil, err
	}
	receipt, err := projectwindowsjob.DecodePreparationControlReceipt(raw, t.Scope, q)
	if err != nil {
		return nil, err
	}
	if err = guard(life); err != nil {
		return nil, err
	}
	if err = life.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(receipt)
}
