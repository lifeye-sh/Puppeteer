package connectivity

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projecthostprep"
	"puppeteer/backend/internal/platform/projectrunner"
)

func (s *Service) HostPreparations(ctx context.Context, t AgentProbeTarget, project, unit string) ([]projecthostprep.Scope, error) {
	if e := s.CheckAgentProbe(ctx, t); e != nil {
		return nil, e
	}
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	ch := s.agents.active[t.AgentID]
	if ch == nil || ch.epoch != t.ConnectionEpoch {
		return nil, ErrAgentOffline
	}
	out := []projecthostprep.Scope{}
	for _, scope := range ch.hostPreparations {
		if scope.ProjectID == project && scope.UnitID == unit {
			out = append(out, scope)
		}
	}
	return out, nil
}
func (s *Service) RunHostPreparation(ctx context.Context, t AgentProbeTarget, m projecthostprep.Message, guard func(context.Context) error) (projecthostprep.Receipt, error) {
	var out projecthostprep.Receipt
	if guard == nil || !m.Valid(t.Capability.Platform.OS, time.Now().UTC()) || m.AgentID != t.AgentID || m.AssetID != t.AssetID || m.Epoch != t.ConnectionEpoch {
		return out, fault.Denied
	}
	catalog, e := s.HostPreparations(ctx, t, m.Scope.ProjectID, m.Scope.UnitID)
	if e != nil {
		return out, e
	}
	if !slices.Contains(catalog, m.Scope) {
		return out, fault.Denied
	}
	if e = guard(ctx); e != nil {
		return out, e
	}
	s.agents.mu.Lock()
	ch := s.agents.active[t.AgentID]
	s.agents.mu.Unlock()
	if ch == nil || ch.epoch != t.ConnectionEpoch {
		return out, ErrAgentOffline
	}
	select {
	case ch.fileSlots <- struct{}{}:
		defer func() { <-ch.fileSlots }()
	default:
		return out, fault.Conflict
	}
	life, done := context.WithDeadline(ctx, m.Deadline)
	defer done()
	stream, e := ch.mux.OpenStream()
	if e != nil {
		return out, e
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	stream.SetDeadline(m.Deadline)
	if e = guard(life); e != nil {
		return out, e
	}
	if e = projectrunner.WriteProbeFrame(stream, m); e != nil {
		return out, e
	}
	raw, e := projectrunner.ReadProbeFrame(stream)
	if e != nil {
		return out, e
	}
	if json.Unmarshal(raw, &out) != nil || !out.Valid(m) {
		return out, fault.Conflict
	}
	return out, guard(life)
}
