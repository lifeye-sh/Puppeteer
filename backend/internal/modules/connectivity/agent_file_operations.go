package connectivity

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

func (s *Service) DispatchAgentFileOperation(ctx context.Context, t AgentFileTarget, m projectrunner.FileOperationMessage, authorize func(context.Context) error) (projectrunner.FileOperationResult, error) {
	var zero projectrunner.FileOperationResult
	q := m.Source
	if authorize == nil || !t.Operations || m.ConnectionEpoch != t.ConnectionEpoch || (q.Compose != nil) != t.Compose || (q.IIS != nil) != (t.IISScopeSHA256 != "") || q.IIS != nil && q.IIS.ScopeSHA256 != t.IISScopeSHA256 || q.Binding.ProjectID != t.ProjectID || q.UnitID != t.UnitID || q.Binding.TargetID != t.AssetID || q.Binding.RunnerID != t.AgentID || q.Platform != t.Capability.Platform {
		return zero, fault.Denied
	}
	guard := func(c context.Context) error {
		if e := m.Fresh(time.Now().UTC()); e != nil {
			return e
		}
		if e := s.CheckAgentFiles(c, t); e != nil {
			return e
		}
		return authorize(c)
	}
	var err error
	if err = guard(ctx); err != nil {
		return zero, err
	}
	s.agents.mu.Lock()
	ch := s.agents.active[t.AgentID]
	s.agents.mu.Unlock()
	if ch == nil || ch.epoch != t.ConnectionEpoch {
		return zero, ErrAgentOffline
	}
	select {
	case ch.fileSlots <- struct{}{}:
		defer func() { <-ch.fileSlots }()
	default:
		return zero, fault.Conflict
	}
	deadline := m.Deadline
	life, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return zero, err
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(deadline)
	if err = guard(life); err != nil {
		return zero, err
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
				c, end := context.WithTimeout(life, time.Second)
				e := guard(c)
				end()
				if e != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	if err = projectrunner.WriteProbeFrame(stream, m); err != nil {
		return zero, err
	}

	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return zero, err
	}
	var receipt projectrunner.FileOperationResponse
	if err = projectrunner.DecodeBounded(raw, &receipt); err != nil {
		return zero, err
	}
	if err = receipt.Validate(m); err != nil {
		return zero, err
	}
	if err = guard(life); err != nil {
		return zero, err
	}
	if err = life.Err(); err != nil {
		return zero, err
	}
	return receipt.Result, nil
}
