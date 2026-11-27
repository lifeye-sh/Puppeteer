//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/windows/svc"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/platform/winprivate"
)

// The SCM entry validates the machine installation before calling this handler.
type windowsService struct {
	// prepare validates local configuration only; it must not start background
	// work. Both prepare and the returned worker must honor cancellation.
	prepare   func(context.Context) (func(context.Context) error, error)
	startWait time.Duration
	stopWait  time.Duration
}

var _ svc.Handler = (*windowsService)(nil)

const (
	serviceInvalid uint32 = iota + 1
	serviceInitFailed
	serviceWorkerFailed
	serviceStartTimeout
	serviceStopTimeout
	serviceControlLost
)

func newWindowsService(configPath string) *windowsService {
	return &windowsService{prepare: func(ctx context.Context) (func(context.Context) error, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := winprivate.RequireLocalSystem(); err != nil {
			return nil, err
		}
		raw, err := (winprivate.MachineStore{}).Read(configPath)
		if err != nil {
			return nil, errors.New("private service configuration unavailable")
		}
		defer clear(raw)
		return prepareWindowsConfig(ctx, configPath, raw)
	}}
}

// Parsing and validation are independently testable without impersonating a
// service account. Only newWindowsService may load production service config.
func prepareWindowsConfig(ctx context.Context, configPath string, raw []byte) (func(context.Context) error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var c agent.Config
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return nil, errors.New("invalid service configuration")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("invalid trailing configuration")
	}
	id, err := uuid.Parse(c.AgentID)
	keyValid := func(key string) bool { b, e := hex.DecodeString(key); return e == nil && len(b) == 32 }
	if err != nil || id == uuid.Nil || id.String() != c.AgentID || !keyValid(c.DeviceKey) || (c.PendingKey != "" && !keyValid(c.PendingKey)) {
		return nil, errors.New("invalid service identity")
	}
	if c.ProbeAssetID != "" {
		probe, err := uuid.Parse(c.ProbeAssetID)
		if err != nil || probe == uuid.Nil || probe.String() != c.ProbeAssetID {
			return nil, errors.New("invalid probe binding")
		}
	}
	// These paths/modes await Windows-specific identity and lifecycle work.
	if err := c.ValidateDeploymentUnits(); err != nil {
		return nil, errors.New("invalid Windows deployment configuration")
	}
	if c.AllowInsecureDevelopment || c.Updates != nil || len(c.DiskPaths) != 0 || c.CAFile != "" || c.CertFile != "" || c.KeyFile != "" {
		return nil, errors.New("unsupported Windows service configuration")
	}
	client, err := c.Client()
	if err != nil {
		return nil, errors.New("invalid service transport")
	}
	client.CloseIdleConnections()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return func(ctx context.Context) error { return runAgent(ctx, c, configPath, "") }, nil
}

func (h *windowsService) Execute(_ []string, controls <-chan svc.ChangeRequest, statuses chan<- svc.Status) (bool, uint32) {
	if h == nil || h.prepare == nil {
		return true, serviceInvalid
	}
	startWait, stopWait := h.startWait, h.stopWait
	if startWait <= 0 {
		startWait = 30 * time.Second
	}
	if stopWait <= 0 {
		stopWait = 30 * time.Second
	}
	hint := func(d time.Duration) uint32 {
		ms := d.Milliseconds()
		if ms < 1 {
			return 1
		}
		if ms > int64(^uint32(0)) {
			return ^uint32(0)
		}
		return uint32(ms)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	state := svc.Status{State: svc.StartPending, CheckPoint: 1, WaitHint: hint(startWait)}
	statuses <- state
	type prepared struct {
		run func(context.Context) error
		err error
	}
	initResult := make(chan prepared, 1)
	go func() { run, err := h.prepare(ctx); initResult <- prepared{run, err} }()
	var initialized <-chan prepared = initResult
	var completed <-chan error
	startup := time.NewTimer(startWait)
	defer startup.Stop()
	startDeadline := startup.C
	var shutdown *time.Timer
	var stopDeadline <-chan time.Time
	defer func() {
		if shutdown != nil {
			shutdown.Stop()
		}
	}()
	var failure uint32
	var stopAt time.Time
	startAt := time.Now().Add(startWait)
	stop := func(code uint32) {
		if failure == 0 {
			failure = code
		}
		if state.State == svc.StopPending {
			return
		}
		startup.Stop()
		startDeadline = nil
		cancel()
		stopAt = time.Now().Add(stopWait)
		state = svc.Status{State: svc.StopPending, CheckPoint: 1, WaitHint: hint(stopWait)}
		statuses <- state
		shutdown = time.NewTimer(stopWait)
		stopDeadline = shutdown.C
	}
	finish := func(err error, unexpected uint32) (bool, uint32) {
		if failure == 0 && !stopAt.IsZero() && !time.Now().Before(stopAt) {
			failure = serviceStopTimeout
		}
		if failure == 0 && (state.State != svc.StopPending || (err != nil && !errors.Is(err, context.Canceled))) {
			failure = unexpected
		}
		// svc.Run emits Stopped after Execute returns. Never send Stopped here
		// or return while initialization/the worker still owns resources.
		return failure != 0, failure
	}
	for {
		select {
		case result := <-initialized:
			initialized = nil
			if state.State == svc.StartPending && !time.Now().Before(startAt) {
				stop(serviceStartTimeout)
			}
			if state.State == svc.StopPending {
				return finish(result.err, serviceInitFailed)
			}
			if result.err != nil || result.run == nil {
				return true, serviceInitFailed
			}
			startup.Stop()
			startDeadline = nil
			state = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
			statuses <- state
			done := make(chan error, 1)
			completed = done
			go func() { done <- result.run(ctx) }()
		case err := <-completed:
			return finish(err, serviceWorkerFailed)
		case request, ok := <-controls:
			if !ok {
				controls = nil
				stop(serviceControlLost)
				continue
			}
			switch request.Cmd {
			case svc.Stop, svc.Shutdown:
				if state.State == svc.StopPending {
					statuses <- state
				} else {
					stop(0)
				}
			default:
				// Interrogate and unsupported pause/reload commands never reuse
				// the caller's CurrentStatus or change accepted controls.
				statuses <- state
			}
		case <-startDeadline:
			stop(serviceStartTimeout)
		case <-stopDeadline:
			stopDeadline = nil
			if failure == 0 {
				failure = serviceStopTimeout
			}
			// Do not invent progress or claim termination while cleanup hangs.
			// Keep the last StopPending checkpoint. SCM can detect the timeout;
			// once the worker actually returns we report a nonzero exit code.
		}
	}
}
