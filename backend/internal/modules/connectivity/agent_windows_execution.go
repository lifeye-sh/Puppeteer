package connectivity

import (
	"context"
	"encoding/json"
	"github.com/hashicorp/yamux"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"time"
)

func (ch *agentChannel) registerWindowsExecutionUnits(requested bool, units []projectwindowsjob.Scope) error {
	if !requested {
		if len(units) > 0 {
			return projectrunner.ErrInvalid
		}
		return nil
	}
	if len(units) < 1 || len(units) > 16 || len(ch.windowsServiceUnits) == 0 {
		return projectrunner.ErrUnsupported
	}
	accepted := map[string]projectwindowsjob.Scope{}
	for _, u := range units {
		if u.EnvironmentOnly() || u.Validate() != nil || ch.windowsServiceUnits[u.Owner.UnitID] != u || accepted[u.Owner.UnitID].Owner.UnitID != "" {
			return projectrunner.ErrInvalid
		}
		accepted[u.Owner.UnitID] = u
	}
	ch.windowsExecutionUnits = accepted
	return nil
}

type AgentWindowsExecutionTarget struct{ AgentWindowsPreparationTarget }

func (s *Service) ResolveAgentWindowsExecution(ctx context.Context, assetID, projectID, unitID string) (AgentWindowsExecutionTarget, error) {
	base, err := s.ResolveAgentWindowsPreparation(ctx, assetID, projectID, unitID)
	out := AgentWindowsExecutionTarget{base}
	if err != nil {
		return out, err
	}
	return out, s.CheckAgentWindowsExecution(ctx, out)
}
func (s *Service) CheckAgentWindowsExecution(ctx context.Context, t AgentWindowsExecutionTarget) error {
	if err := s.CheckAgentWindowsPreparation(ctx, t.AgentWindowsPreparationTarget); err != nil {
		return err
	}
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	ch := s.agents.active[t.AgentID]
	if ch == nil || ch.epoch != t.ConnectionEpoch || ch.windowsExecutionUnits[t.Scope.Owner.UnitID] != t.Scope {
		return projectrunner.ErrUnsupported
	}
	return nil
}

// DispatchAgentWindowsExecution is internal. Persist the attempt, approval and
// exclusive asset reservation first. Ambiguous dispatch/receipt errors must keep
// ownership until a fresh authorized status or interrupted-resolution result is
// committed; never infer that a service mutation did not happen from EOF.
func (s *Service) DispatchAgentWindowsExecution(ctx context.Context, t AgentWindowsExecutionTarget, m projectwindowsjob.ExecutionMessage, authorize func(context.Context) error) ([]byte, error) {
	digest, err := t.Scope.Digest()
	if err != nil || authorize == nil || m.Validate() != nil || m.Request.Validate(t.Scope) != nil || m.ScopeSHA256 != digest || m.ConnectionEpoch != t.ConnectionEpoch || m.Request.Preparation.Files.Platform != t.Capability.Platform {
		return nil, fault.Denied
	}
	guard := func(c context.Context) error {
		if err := c.Err(); err != nil {
			return err
		}
		if err := m.Fresh(time.Now().UTC()); err != nil {
			return err
		}
		if err := s.CheckAgentWindowsExecution(c, t); err != nil {
			return err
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
	if m.Type == projectwindowsjob.OutputStream && !ch.windowsOutput {
		return nil, projectrunner.ErrUnsupported
	}
	if m.Operation != nil && !ch.windowsOperations {
		return nil, projectrunner.ErrUnsupported
	}
	if m.Type == projectwindowsjob.ExecutionRuntimeStream && !ch.windowsRuntime {
		return nil, projectrunner.ErrUnsupported
	}
	select {
	case ch.fileSlots <- struct{}{}:
		defer func() { <-ch.fileSlots }()
	default:
		return nil, fault.Conflict
	}
	return transferWindowsExecution(ctx, ch.mux, t.Scope, m, guard)
}
func transferWindowsExecution(ctx context.Context, mux *yamux.Session, scope projectwindowsjob.Scope, m projectwindowsjob.ExecutionMessage, guard func(context.Context) error) ([]byte, error) {
	life, cancel := context.WithDeadline(ctx, m.Deadline)
	defer cancel()
	stream, err := mux.OpenStream()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	_ = stream.SetDeadline(m.Deadline)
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
	if err = projectrunner.WriteProbeFrame(stream, m); err != nil {
		return nil, err
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return nil, err
	}
	receipt, err := projectwindowsjob.DecodeExecutionReceipt(raw, scope, m)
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
