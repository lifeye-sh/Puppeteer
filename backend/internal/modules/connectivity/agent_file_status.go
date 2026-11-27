package connectivity

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

// ConfirmAgentFiles only reads evidence. It cannot resume, retry or repair an
// execution, and requires fresh caller authorization before and after the read.
func (s *Service) ConfirmAgentFiles(ctx context.Context, t AgentFileTarget, q projectrunner.FileRequest, authorize func(context.Context) error) ([]byte, error) {
	result, err := s.ReadAgentFileStatus(ctx, t, q, authorize, false)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result.Receipt)
}
func (s *Service) ReconcileAgentFiles(ctx context.Context, t AgentFileTarget, q projectrunner.FileRequest, authorize func(context.Context) error) ([]byte, error) {
	result, err := s.ReadAgentFileStatus(ctx, t, q, authorize, true)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result.Receipt)
}
func (s *Service) ReadAgentFileStatus(ctx context.Context, t AgentFileTarget, q projectrunner.FileRequest, authorize func(context.Context) error, reconcile bool) (*projectrunner.FileStatusReceipt, error) {
	kind := projectrunner.FileStatusStream
	if reconcile {
		kind = projectrunner.FileReconcileStream
	}
	return s.readAgentFileStatus(ctx, t, q, authorize, kind)
}
func (s *Service) ReadAgentFileRuntime(ctx context.Context, t AgentFileTarget, q projectrunner.FileRequest, authorize func(context.Context) error) (*projectrunner.FileStatusReceipt, error) {
	if !t.Operations {
		return s.ReadAgentFileStatus(ctx, t, q, authorize, false)
	}
	return s.readAgentFileStatus(ctx, t, q, authorize, projectrunner.FileRuntimeStream)
}
func (s *Service) readAgentFileStatus(ctx context.Context, t AgentFileTarget, q projectrunner.FileRequest, authorize func(context.Context) error, kind string) (*projectrunner.FileStatusReceipt, error) {
	if (q.IIS != nil) != (t.IISScopeSHA256 != "") || q.IIS != nil && q.IIS.ScopeSHA256 != t.IISScopeSHA256 {
		return nil, fault.Denied
	}
	if authorize == nil || (q.Compose != nil) != t.Compose || q.RetainVersions > 0 && !t.Retention || q.Validate() != nil || q.Binding.ProjectID != t.ProjectID || q.UnitID != t.UnitID || q.Binding.TargetID != t.AssetID || q.Binding.RunnerID != t.AgentID || q.Platform != t.Capability.Platform {
		return nil, fault.Denied
	}
	life, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	guard := func() error {
		if err := s.CheckAgentFiles(life, t); err != nil {
			return err
		}
		return authorize(life)
	}
	if err := guard(); err != nil {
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
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	now := time.Now().UTC()
	deadline, _ := life.Deadline()
	query := projectrunner.FileStatusQuery{Type: kind, ConnectionEpoch: t.ConnectionEpoch, QueryID: uuid.NewString(), Request: q, IssuedAt: now, Deadline: deadline.UTC()}
	_ = stream.SetDeadline(deadline)
	if err = projectrunner.WriteProbeFrame(stream, query); err != nil {
		return nil, err
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return nil, err
	}
	receipt, err := projectrunner.DecodeFileStatusReceipt(raw, query)
	if err != nil {
		return nil, err
	}
	if err = guard(); err != nil {
		return nil, err
	}
	if query.Fresh(time.Now().UTC()) != nil || life.Err() != nil {
		return nil, fault.Conflict
	}
	return &receipt, nil
}
