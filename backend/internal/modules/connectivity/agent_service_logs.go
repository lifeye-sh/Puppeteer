package connectivity

import (
	"context"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

// ReadAgentServiceLogs reads only a currently installed owned service invocation.
func (s *Service) ReadAgentServiceLogs(ctx context.Context, t AgentServiceTarget, q projectservicejob.Request, authorize func(context.Context) error) (projectservicejob.LogsReceipt, error) {
	if authorize == nil || !t.LogsSupported || q.Validate(t.Scope) != nil || q.Files.Binding.ProjectID != t.Scope.Owner.ProjectID || q.Files.UnitID != t.Scope.Owner.UnitID || q.Files.Binding.TargetID != t.AssetID || q.Files.Binding.RunnerID != t.AgentID || q.Files.Platform != t.Capability.Platform {
		return projectservicejob.LogsReceipt{}, fault.Denied
	}
	life, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	guard := func() error {
		if err := s.CheckAgentService(life, t); err != nil {
			return err
		}
		return authorize(life)
	}
	if err := guard(); err != nil {
		return projectservicejob.LogsReceipt{}, err
	}
	s.agents.mu.Lock()
	ch := s.agents.active[t.AgentID]
	s.agents.mu.Unlock()
	if ch == nil || ch.epoch != t.ConnectionEpoch {
		return projectservicejob.LogsReceipt{}, ErrAgentOffline
	}
	select {
	case ch.fileSlots <- struct{}{}:
		defer func() { <-ch.fileSlots }()
	default:
		return projectservicejob.LogsReceipt{}, fault.Conflict
	}
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return projectservicejob.LogsReceipt{}, err
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	now := time.Now().UTC()
	deadline, _ := life.Deadline()
	scopeDigest, _ := t.Scope.Digest()
	query := projectservicejob.LogsQuery{ScopeSHA256: scopeDigest, Type: projectservicejob.LogsStream, ConnectionEpoch: t.ConnectionEpoch, QueryID: uuid.NewString(), Request: q, IssuedAt: now, Deadline: deadline.UTC()}
	_ = stream.SetDeadline(deadline)
	if err = projectrunner.WriteProbeFrame(stream, query); err != nil {
		return projectservicejob.LogsReceipt{}, err
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return projectservicejob.LogsReceipt{}, err
	}
	receipt, err := projectservicejob.DecodeLogsReceipt(raw, t.Scope, query)
	if err != nil {
		return projectservicejob.LogsReceipt{}, err
	}
	if err = guard(); err != nil {
		return projectservicejob.LogsReceipt{}, err
	}
	if query.Fresh(time.Now().UTC()) != nil || life.Err() != nil {
		return projectservicejob.LogsReceipt{}, fault.Conflict
	}
	return receipt, nil
}
