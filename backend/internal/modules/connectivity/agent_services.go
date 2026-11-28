package connectivity

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

type AgentServiceTarget struct {
	OperationRecoverySupported bool
	OperationSupported         bool
	RuntimeSupported           bool
	AgentProbeTarget
	Scope                   projectservicejob.Scope
	EnvironmentSupported    bool
	LogsSupported           bool
	PreflightSupported      bool
	RetentionSupported      bool
	StateDirectorySupported bool
}

func (s *Service) ResolveAgentService(ctx context.Context, assetID, projectID, unitID string) (AgentServiceTarget, error) {
	var out AgentServiceTarget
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
		out.Scope = ch.serviceUnits[unitID]
		out.EnvironmentSupported = ch.serviceEnvironment
		out.LogsSupported = ch.serviceLogs
		out.PreflightSupported = ch.servicePreflight
		out.RetentionSupported = ch.serviceRetention
		out.StateDirectorySupported = ch.serviceStateDirectory
		out.RuntimeSupported = ch.serviceRuntime
		out.OperationSupported = ch.serviceOperation
		out.OperationRecoverySupported = ch.serviceOperationRecovery
	}
	s.agents.mu.Unlock()
	if out.Scope.Owner.ProjectID != projectID || out.Scope.Owner.UnitID != unitID {
		return out, projectrunner.ErrUnsupported
	}
	return out, s.CheckAgentService(ctx, out)
}
func (s *Service) CheckAgentService(ctx context.Context, t AgentServiceTarget) error {
	if err := s.CheckAgentProbe(ctx, t.AgentProbeTarget); err != nil {
		return err
	}
	if t.Scope.Validate() != nil || t.Scope.Owner.TargetID != t.AssetID || t.Scope.Owner.RunnerID != t.AgentID {
		return projectrunner.ErrUnsupported
	}
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	ch := s.agents.active[t.AgentID]
	if ch == nil || ch.epoch != t.ConnectionEpoch || ch.serviceUnits[t.Scope.Owner.UnitID] != t.Scope || ch.serviceEnvironment != t.EnvironmentSupported || ch.serviceLogs != t.LogsSupported || ch.servicePreflight != t.PreflightSupported || ch.serviceRetention != t.RetentionSupported || ch.serviceStateDirectory != t.StateDirectorySupported || ch.serviceRuntime != t.RuntimeSupported || ch.serviceOperation != t.OperationSupported || ch.serviceOperationRecovery != t.OperationRecoverySupported {
		return projectrunner.ErrUnsupported
	}
	return nil
}

// ApplyAgentService is internal. A coordinator must persist the asset lock and
// run before dispatch, and retain unknown ownership after any ambiguous result.
func (s *Service) ApplyAgentService(ctx context.Context, t AgentServiceTarget, q projectservicejob.Request, data []byte, authorize func(context.Context) error, environments ...[]byte) ([]byte, error) {
	if q.Spec.PersistentData && !t.StateDirectorySupported {
		return nil, fault.Conflict
	}
	if q.RetainVersions > 0 && !t.RetentionSupported {
		return nil, fault.Conflict
	}
	if len(environments) > 1 {
		return nil, fault.Invalid
	}
	var environment []byte
	if len(environments) == 1 {
		environment = environments[0]
	}
	if q.VerifyEnvironment(environment) != nil {
		return nil, fault.Invalid
	}
	if q.EnvironmentSize > 0 && !t.EnvironmentSupported {
		return nil, projectrunner.ErrUnsupported
	}
	if authorize == nil || q.Validate(t.Scope) != nil || q.Files.Platform != t.Capability.Platform || int64(len(data)) != q.Files.ArtifactSize {
		return nil, fault.Denied
	}
	scopeDigest, err := t.Scope.Digest()
	if err != nil {
		return nil, err
	}
	digest, err := q.Files.Digest()
	if err != nil {
		return nil, err
	}
	grant := projectrunner.FileGrant{Binding: q.Files.Binding, UnitID: q.Files.UnitID, RequestSHA256: digest, Platform: t.Capability.Platform, ExpiresAt: q.Files.Deadline}
	guard := func(c context.Context) error {
		if e := q.Files.Authorize(time.Now().UTC(), grant); e != nil {
			return e
		}
		if e := s.CheckAgentService(c, t); e != nil {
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
	life, cancel := context.WithDeadline(ctx, q.Files.Deadline)
	defer cancel()
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(q.Files.Deadline)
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
	if err = projectrunner.WriteProbeFrame(stream, projectservicejob.Message{Type: projectservicejob.Stream, ConnectionEpoch: t.ConnectionEpoch, ScopeSHA256: scopeDigest, Request: q}); err != nil {
		return nil, err
	}
	if _, err = io.CopyBuffer(stream, struct{ io.Reader }{bytes.NewReader(data)}, make([]byte, 32<<10)); err != nil {
		return nil, err
	}
	if len(environment) > 0 {
		if _, err = stream.Write(environment); err != nil {
			return nil, err
		}
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return nil, err
	}
	receipt, err := projectservicejob.DecodeReceipt(raw, t.Scope, q)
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
