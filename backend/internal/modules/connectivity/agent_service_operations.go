package connectivity

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"time"
)

func (s *Service) ApplyAgentServiceOperation(ctx context.Context, t AgentServiceTarget, q projectservicejob.OperationRequest, source projectservicejob.Request, recovery bool, authorize func(context.Context) error, resolve ...bool) ([]byte, error) {
	resolution := len(resolve) == 1 && resolve[0]
	if len(resolve) > 1 || resolution && (!recovery || !t.OperationRecoverySupported) {
		return nil, fault.Invalid
	}
	if !t.OperationSupported || authorize == nil || q.Validate(t.Scope) != nil || source.Validate(t.Scope) != nil || q.Platform != t.Capability.Platform {
		return nil, fault.Denied
	}

	scopeDigest, err := t.Scope.Digest()
	if err != nil {
		return nil, err
	}
	guard := func(c context.Context) error {
		if e := q.Fresh(t.Scope, time.Now().UTC()); !recovery && e != nil {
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
	deadline := q.Deadline
	if recovery {
		deadline = time.Now().UTC().Add(15 * time.Second)
	}
	life, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(deadline)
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
	kind := projectservicejob.OperationStream
	if recovery {
		kind = projectservicejob.OperationStatusStream
		if resolution {
			kind = projectservicejob.OperationResolveStream
		}
	}
	message := projectservicejob.OperationMessage{Type: kind, ConnectionEpoch: t.ConnectionEpoch, QueryID: uuid.NewString(), ScopeSHA256: scopeDigest, Source: source, Request: q, IssuedAt: time.Now().UTC(), Deadline: deadline.UTC()}
	if err = message.Fresh(t.Scope, time.Now().UTC()); err != nil {
		return nil, err
	}
	if err = projectrunner.WriteProbeFrame(stream, message); err != nil {
		return nil, err
	}

	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return nil, err
	}
	var receipt projectservicejob.OperationResponse
	if err = projectrunner.DecodeBounded(raw, &receipt); err != nil {
		return nil, err
	}
	if err = receipt.Validate(t.Scope, message); err != nil {
		return nil, err
	}
	if err = guard(life); err != nil {
		return nil, err
	}
	if err = life.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(receipt.Record)
}
