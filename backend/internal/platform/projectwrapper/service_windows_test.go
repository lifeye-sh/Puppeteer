//go:build windows

package projectwrapper

import (
	"context"
	"errors"
	"golang.org/x/sys/windows/svc"
	"puppeteer/backend/internal/platform/winjob"
	"sync"
	"testing"
	"time"
)

type fakeApplication struct {
	done   chan struct{}
	once   sync.Once
	result winjob.Result
}

func (p *fakeApplication) Wait() winjob.Result { <-p.done; return p.result }
func (p *fakeApplication) Stop() winjob.Result { p.once.Do(func() { close(p.done) }); return p.Wait() }
func serviceHarness(t *testing.T, h *service) (chan svc.ChangeRequest, chan svc.Status, chan uint32) {
	t.Helper()
	controls := make(chan svc.ChangeRequest, 8)
	states := make(chan svc.Status, 16)
	end := make(chan uint32, 1)
	go func() { _, code := h.Execute(nil, controls, states); end <- code }()
	return controls, states, end
}
func expectState(t *testing.T, states chan svc.Status, want svc.State) {
	t.Helper()
	select {
	case state := <-states:
		if state.State != want {
			t.Fatal(state, want)
		}
	case <-time.After(time.Second):
		t.Fatal("missing state", want)
	}
}
func expectExit(t *testing.T, end chan uint32, want uint32) {
	t.Helper()
	select {
	case code := <-end:
		if code != want {
			t.Fatal(code, want)
		}
	case <-time.After(time.Second):
		t.Fatal("service failed to exit")
	}
}
func TestWrapperServiceLifecycle(t *testing.T) {
	for _, mode := range []string{"stop", "shutdown", "closed-controls", "exit", "cleanup-failure"} {
		t.Run(mode, func(t *testing.T) {
			p := &fakeApplication{done: make(chan struct{})}
			if mode == "cleanup-failure" {
				p.result.Err = errors.New("unknown cleanup")
			}
			h := &service{prepare: func(ctx context.Context) (application, error) {
				go func() {
					select {
					case <-ctx.Done():
						p.Stop()
					case <-p.done:
					}
				}()
				return p, nil
			}}
			controls, states, end := serviceHarness(t, h)
			expectState(t, states, svc.StartPending)
			expectState(t, states, svc.Running)
			controls <- svc.ChangeRequest{Cmd: svc.Interrogate}
			expectState(t, states, svc.Running)
			switch mode {
			case "exit":
				p.Stop()
				expectExit(t, end, exitUnexpected)
			case "closed-controls":
				close(controls)
				expectState(t, states, svc.StopPending)
				expectExit(t, end, exitControlLost)
			default:
				command := svc.Stop
				if mode == "shutdown" {
					command = svc.Shutdown
				}
				controls <- svc.ChangeRequest{Cmd: command}
				expectState(t, states, svc.StopPending)
				want := uint32(0)
				if mode == "cleanup-failure" {
					want = exitCleanup
				}
				expectExit(t, end, want)
			}
		})
	}
}
func TestWrapperServicePendingCancellation(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		h := &service{startTimeout: 40 * time.Millisecond, prepare: func(ctx context.Context) (application, error) { <-ctx.Done(); return nil, ctx.Err() }}
		controls, states, end := serviceHarness(t, h)
		expectState(t, states, svc.StartPending)
		if !timeout {
			controls <- svc.ChangeRequest{Cmd: svc.Stop}
		}
		expectState(t, states, svc.StopPending)
		want := uint32(0)
		if timeout {
			want = exitTimeout
		}
		expectExit(t, end, want)
	}
	h := &service{prepare: func(context.Context) (application, error) { return nil, errors.New("invalid config") }}
	_, states, end := serviceHarness(t, h)
	expectState(t, states, svc.StartPending)
	expectExit(t, end, exitStart)
}

func TestWrapperStopInvokesOwnedProcessStop(t *testing.T) {
	p := &fakeApplication{done: make(chan struct{})}
	h := &service{prepare: func(context.Context) (application, error) { return p, nil }}
	controls, states, end := serviceHarness(t, h)
	expectState(t, states, svc.StartPending)
	expectState(t, states, svc.Running)
	controls <- svc.ChangeRequest{Cmd: svc.Stop}
	expectState(t, states, svc.StopPending)
	expectExit(t, end, 0)
	select {
	case <-p.done:
	default:
		t.Fatal("owned process not stopped")
	}
}
