package connectivity

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/wincontainer"
	"slices"
	"time"
)

func (ch *agentChannel) registerWindowsContainers(capabilities []string, scopes []wincontainer.Scope) bool {
	if slices.Contains(capabilities, wincontainer.Stream) != (len(scopes) > 0) || len(scopes) > 16 {
		return false
	}
	seen := map[string]bool{}
	for _, scope := range scopes {
		if !ch.probe || ch.probePlatform.OS != "windows" || ch.probePlatform.Architecture != "amd64" || !scope.Valid() || seen[scope.UnitID] {
			return false
		}
		seen[scope.UnitID] = true
	}
	ch.windowsContainerUnits = scopes
	return true
}
func (s *Service) WindowsContainerScope(ctx context.Context, t AgentProbeTarget, project, unit string) (wincontainer.Scope, error) {
	var zero wincontainer.Scope
	if err := s.CheckAgentProbe(ctx, t); err != nil {
		return zero, err
	}
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	ch := s.agents.active[t.AgentID]
	if ch != nil && ch.epoch == t.ConnectionEpoch {
		for _, scope := range ch.windowsContainerUnits {
			if scope.ProjectID == project && scope.UnitID == unit {
				return scope, nil
			}
		}
	}
	return zero, projectrunner.ErrUnsupported
}
func (s *Service) RunWindowsContainer(ctx context.Context, t AgentProbeTarget, m wincontainer.Message, authorize func(context.Context) error) (wincontainer.Receipt, error) {
	var r wincontainer.Receipt
	m.QueryID = uuid.NewString()
	m.Deadline = time.Now().UTC().Add(3 * time.Minute)
	m.Epoch = t.ConnectionEpoch
	if !m.Valid(time.Now()) || m.AssetID != t.AssetID || m.AgentID != t.AgentID || authorize == nil {
		return r, fault.Denied
	}
	guard := func(c context.Context) error {
		scope, err := s.WindowsContainerScope(c, t, m.Scope.ProjectID, m.Scope.UnitID)
		if err != nil {
			return err
		}
		if scope != m.Scope {
			return fault.Conflict
		}
		return authorize(c)
	}
	if err := guard(ctx); err != nil {
		return r, err
	}
	s.agents.mu.Lock()
	ch := s.agents.active[t.AgentID]
	s.agents.mu.Unlock()
	if ch == nil || ch.epoch != t.ConnectionEpoch {
		return r, ErrAgentOffline
	}
	select {
	case ch.fileSlots <- struct{}{}:
		defer func() { <-ch.fileSlots }()
	default:
		return r, fault.Conflict
	}
	life, done := context.WithDeadline(ctx, m.Deadline)
	defer done()
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return r, err
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(m.Deadline)
	if err = guard(life); err != nil {
		return r, err
	}
	checked := make(chan struct{})
	go func() {
		defer close(checked)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-ticker.C:
				if guard(life) != nil {
					done()
					return
				}
			}
		}
	}()
	defer func() { done(); <-checked }()
	if err = projectrunner.WriteProbeFrame(stream, m); err != nil {
		return r, err
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return r, err
	}
	if json.Unmarshal(raw, &r) != nil || !r.Valid(m) {
		return r, fault.Invalid
	}
	return r, guard(life)
}
