package connectivity

import (
	"context"

	"bytes"
	"io"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

// PreflightAgentService reads prerequisites without admitting a deployment.
func (s *Service) PreflightAgentService(ctx context.Context, t AgentServiceTarget, q projectservicejob.Request, data []byte, authorize func(context.Context) error) (projectservicejob.PreflightReceipt, error) {
	if authorize == nil || !t.PreflightSupported || q.Validate(t.Scope) != nil || q.Files.Binding.ProjectID != t.Scope.Owner.ProjectID || q.Files.UnitID != t.Scope.Owner.UnitID || q.Files.Binding.TargetID != t.AssetID || q.Files.Binding.RunnerID != t.AgentID || q.Files.Platform != t.Capability.Platform {
		return projectservicejob.PreflightReceipt{}, fault.Denied
	}
	life, cancel := context.WithDeadline(ctx, q.Files.Deadline)
	defer cancel()
	guard := func() error {
		if err := s.CheckAgentService(life, t); err != nil {
			return err
		}
		return authorize(life)
	}
	if err := guard(); err != nil {
		return projectservicejob.PreflightReceipt{}, err
	}
	s.agents.mu.Lock()
	ch := s.agents.active[t.AgentID]
	s.agents.mu.Unlock()
	if ch == nil || ch.epoch != t.ConnectionEpoch {
		return projectservicejob.PreflightReceipt{}, ErrAgentOffline
	}
	select {
	case ch.fileSlots <- struct{}{}:
		defer func() { <-ch.fileSlots }()
	default:
		return projectservicejob.PreflightReceipt{}, fault.Conflict
	}
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return projectservicejob.PreflightReceipt{}, err
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()

	deadline, _ := life.Deadline()

	query := projectservicejob.PreflightMessage{Type: projectservicejob.PreflightStream, ConnectionEpoch: t.ConnectionEpoch, Request: q}
	_ = stream.SetDeadline(deadline)
	if err = projectrunner.WriteProbeFrame(stream, query); err != nil {
		return projectservicejob.PreflightReceipt{}, err
	}
	if _, err = io.Copy(stream, bytes.NewReader(data)); err != nil {
		return projectservicejob.PreflightReceipt{}, err
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return projectservicejob.PreflightReceipt{}, err
	}
	receipt, err := projectservicejob.DecodePreflightReceipt(raw, t.Scope, query)
	if err != nil {
		return projectservicejob.PreflightReceipt{}, err
	}
	if err = guard(); err != nil {
		return projectservicejob.PreflightReceipt{}, err
	}
	if query.Fresh(time.Now().UTC()) != nil || life.Err() != nil {
		return projectservicejob.PreflightReceipt{}, fault.Conflict
	}
	return receipt, nil
}
