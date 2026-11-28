package connectivity

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/hashicorp/yamux"
	"io"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"time"
)

func (ch *agentChannel) registerWindowsServiceUnits(agentID string, requested bool, units []projectwindowsjob.Scope) error {
	if !requested {
		if len(units) != 0 {
			return projectrunner.ErrInvalid
		}
		return nil
	}
	if !ch.probe || ch.probePlatform.OS != "windows" || !ch.probePlatform.Known() || len(units) < 1 || len(units) > 16 || len(ch.fileUnits) != 0 || len(ch.serviceUnits) != 0 {
		return projectrunner.ErrUnsupported
	}
	accepted := map[string]projectwindowsjob.Scope{}
	for _, s := range units {
		if s.Validate() != nil || s.Owner.RunnerID != agentID || s.Owner.TargetID != ch.probeAssetID || accepted[s.Owner.UnitID].Owner.UnitID != "" {
			return projectrunner.ErrInvalid
		}
		accepted[s.Owner.UnitID] = s
	}
	ch.windowsServiceUnits = accepted
	return nil
}

type AgentWindowsPreparationTarget struct {
	AgentProbeTarget
	Scope               projectwindowsjob.Scope
	OperationsSupported bool
	RetentionSupported  bool
}

func (s *Service) ResolveAgentWindowsPreparation(ctx context.Context, assetID, projectID, unitID string) (AgentWindowsPreparationTarget, error) {
	var out AgentWindowsPreparationTarget
	if !probeID(projectID) || !probeID(unitID) {
		return out, fault.Invalid
	}
	target, err := s.ResolveAgentProbe(ctx, assetID)
	if err != nil {
		return out, err
	}
	out.AgentProbeTarget = target
	s.agents.mu.Lock()
	if ch := s.agents.active[target.AgentID]; ch != nil {
		out.Scope = ch.windowsServiceUnits[unitID]
		out.OperationsSupported = ch.windowsOperations
		out.RetentionSupported = ch.windowsRetention
	}
	s.agents.mu.Unlock()
	if out.Scope.Owner.ProjectID != projectID || out.Scope.Owner.UnitID != unitID {
		return out, projectrunner.ErrUnsupported
	}
	return out, s.CheckAgentWindowsPreparation(ctx, out)
}
func (s *Service) CheckAgentWindowsPreparation(ctx context.Context, t AgentWindowsPreparationTarget) error {
	if err := s.CheckAgentProbe(ctx, t.AgentProbeTarget); err != nil {
		return err
	}
	if t.Capability.Platform.OS != "windows" || t.Scope.Validate() != nil || t.Scope.Owner.TargetID != t.AssetID || t.Scope.Owner.RunnerID != t.AgentID {
		return projectrunner.ErrUnsupported
	}
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	ch := s.agents.active[t.AgentID]
	if ch == nil || ch.epoch != t.ConnectionEpoch || ch.windowsServiceUnits[t.Scope.Owner.UnitID] != t.Scope || ch.windowsRetention != t.RetentionSupported || ch.windowsOperations != t.OperationsSupported {
		return projectrunner.ErrUnsupported
	}
	return nil
}

// Internal only. The coordinator must persist an attempt and exclusive asset
// ownership BEFORE dispatch, and retain that ownership on any ambiguous result.
// A ready result confirms preparation only, not a running/healthy deployment.
func (s *Service) PrepareAgentWindowsService(ctx context.Context, t AgentWindowsPreparationTarget, q projectwindowsjob.PrepareRequest, data []byte, authorize func(context.Context) error) ([]byte, error) {
	if q.RetainVersions > 0 && !t.RetentionSupported {
		return nil, projectrunner.ErrUnsupported
	}
	if authorize == nil || q.Validate(t.Scope) != nil || q.Files.Platform != t.Capability.Platform || int64(len(data)) != q.Files.ArtifactSize {
		return nil, fault.Denied
	}
	m, program, err := projectwindowsjob.NewPreparationMessage(t.Scope, q, t.ConnectionEpoch)
	if err != nil {
		return nil, err
	}
	defer clear(program)
	digest, err := q.Files.Digest()
	if err != nil {
		return nil, err
	}
	grant := projectrunner.FileGrant{Binding: q.Files.Binding, UnitID: q.Files.UnitID, RequestSHA256: digest, Platform: t.Capability.Platform, ExpiresAt: q.Files.Deadline}
	guard := func(c context.Context) error {
		if err := c.Err(); err != nil {
			return err
		}
		if err := q.Files.Authorize(time.Now().UTC(), grant); err != nil {
			return err
		}
		if err := s.CheckAgentWindowsPreparation(c, t); err != nil {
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
	select {
	case ch.fileSlots <- struct{}{}:
		defer func() { <-ch.fileSlots }()
	default:
		return nil, fault.Conflict
	}
	return transferWindowsPreparation(ctx, ch.mux, t.Scope, q, m, data, program, guard)
}

func transferWindowsPreparation(ctx context.Context, mux *yamux.Session, scope projectwindowsjob.Scope, q projectwindowsjob.PrepareRequest, m projectwindowsjob.PreparationMessage, data, program []byte, guard func(context.Context) error) ([]byte, error) {
	life, cancel := context.WithDeadline(ctx, q.Files.Deadline)
	defer cancel()
	stream, err := mux.OpenStream()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	_ = stream.SetDeadline(q.Files.Deadline)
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
	for _, body := range [][]byte{data, program} {
		if _, err = io.CopyBuffer(stream, struct{ io.Reader }{bytes.NewReader(body)}, make([]byte, 32<<10)); err != nil {
			return nil, err
		}
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return nil, err
	}
	receipt, err := projectwindowsjob.DecodePreparedReceipt(raw, scope, q)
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
