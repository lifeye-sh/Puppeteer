package connectivity

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

type AgentFileTarget struct {
	Operations     bool
	IISScopeSHA256 string
	Retention      bool
	Compose        bool
	AgentProbeTarget
	ProjectID, UnitID string
	DirectorySHA256   string
}

func (s *Service) ResolveAgentFiles(ctx context.Context, assetID, projectID, unitID string) (AgentFileTarget, error) {
	var out AgentFileTarget
	if !probeID(projectID) || !probeID(unitID) {
		return out, fault.Invalid
	}
	target, err := s.ResolveAgentProbe(ctx, assetID)
	if err != nil {
		return out, err
	}
	out = AgentFileTarget{AgentProbeTarget: target, ProjectID: projectID, UnitID: unitID}
	s.agents.mu.Lock()
	if ch := s.agents.active[out.AgentID]; ch != nil {
		out.DirectorySHA256 = ch.fileUnits[unitID].DirectorySHA256
		out.Compose = ch.fileUnits[unitID].Compose
		out.IISScopeSHA256 = ch.fileUnits[unitID].IISScopeSHA256
		out.Retention = ch.fileUnits[unitID].Retention
		out.Operations = ch.fileUnits[unitID].Operations
	}
	s.agents.mu.Unlock()
	return out, s.CheckAgentFiles(ctx, out)
}
func (s *Service) CheckAgentFiles(ctx context.Context, t AgentFileTarget) error {
	if err := s.CheckAgentProbe(ctx, t.AgentProbeTarget); err != nil {
		return err
	}
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	ch := s.agents.active[t.AgentID]
	if ch != nil && ch.fileUnits[t.UnitID].IISScopeSHA256 != t.IISScopeSHA256 {
		return projectrunner.ErrUnsupported
	}
	if ch == nil || ch.epoch != t.ConnectionEpoch || ch.fileUnits[t.UnitID].Operations != t.Operations || ch.fileUnits[t.UnitID].Retention != t.Retention || ch.fileUnits[t.UnitID].Compose != t.Compose || ch.fileUnits[t.UnitID].ProjectID != t.ProjectID || ch.fileUnits[t.UnitID].DirectorySHA256 != t.DirectorySHA256 {
		return projectrunner.ErrUnsupported
	}
	return nil
}

// ApplyAgentFiles is an internal authenticated transport. The coordinator MUST
// commit its running/unknown reservation before invoking this write operation.
func (s *Service) ApplyAgentFiles(ctx context.Context, t AgentFileTarget, q projectrunner.FileRequest, data []byte, authorize func(context.Context) error) ([]byte, error) {
	if (q.IIS != nil) != (t.IISScopeSHA256 != "") || q.IIS != nil && q.IIS.ScopeSHA256 != t.IISScopeSHA256 {
		return nil, fault.Denied
	}
	if authorize == nil || q.RetainVersions > 0 && !t.Retention || (q.Compose != nil) != t.Compose || q.Binding.ProjectID != t.ProjectID || q.UnitID != t.UnitID || q.Binding.TargetID != t.AssetID || q.Binding.RunnerID != t.AgentID || q.Platform != t.Capability.Platform || int64(len(data)) != q.ArtifactSize {
		return nil, fault.Denied
	}
	digest, err := q.Digest()
	if err != nil {
		return nil, err
	}
	grant := projectrunner.FileGrant{Binding: q.Binding, UnitID: q.UnitID, RequestSHA256: digest, Platform: t.Capability.Platform, ExpiresAt: q.Deadline}
	guard := func(c context.Context) error {
		if e := q.Authorize(time.Now().UTC(), grant); e != nil {
			return e
		}
		if e := s.CheckAgentFiles(c, t); e != nil {
			return e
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
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(q.Deadline)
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
	if err = projectrunner.WriteProbeFrame(stream, projectrunner.FileMessage{Type: projectrunner.FileStream, ConnectionEpoch: t.ConnectionEpoch, Request: q}); err != nil {
		return nil, err
	}
	if _, err = io.CopyBuffer(stream, struct{ io.Reader }{bytes.NewReader(data)}, make([]byte, 32<<10)); err != nil {
		return nil, err
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return nil, err
	}
	receipt, err := projectrunner.DecodeFileReceipt(raw, q)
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
