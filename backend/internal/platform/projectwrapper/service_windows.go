//go:build windows

package projectwrapper

import (
	"context"
	"errors"
	"golang.org/x/sys/windows/svc"
	"puppeteer/backend/internal/platform/winjob"
	"time"
)

type application interface {
	Wait() winjob.Result
	Stop() winjob.Result
}
type service struct {
	prepare                   func(context.Context) (application, error)
	startTimeout, stopTimeout time.Duration
}

const (
	exitInvalid uint32 = iota + 1
	exitStart
	exitUnexpected
	exitCleanup
	exitTimeout
	exitControlLost
	exitSID
	exitIdentity
	exitConfigRead
	exitCreateProcess
)

type startupError struct {
	code  uint32
	cause error
}

func (e startupError) Error() string { return e.cause.Error() }
func (e startupError) Unwrap() error { return e.cause }

func (h *service) Execute(_ []string, controls <-chan svc.ChangeRequest, statuses chan<- svc.Status) (bool, uint32) {
	if h == nil || h.prepare == nil {
		return true, exitInvalid
	}
	startWait, stopWait := h.startTimeout, h.stopTimeout
	if startWait <= 0 {
		startWait = 30 * time.Second
	}
	if stopWait <= 0 {
		stopWait = 10 * time.Second
	}
	life, cancel := context.WithCancel(context.Background())
	defer cancel()
	state := svc.Status{State: svc.StartPending, CheckPoint: 1, WaitHint: uint32(startWait.Milliseconds())}
	statuses <- state
	type prepared struct {
		process application
		err     error
	}
	ready := make(chan prepared, 1)
	go func() {
		p, e := h.prepare(life)
		if life.Err() != nil && p != nil {
			p.Stop()
		}
		ready <- prepared{p, e}
	}()
	startTimer := time.NewTimer(startWait)
	defer startTimer.Stop()
	var process application
	var finished <-chan winjob.Result
	var stopping <-chan time.Time
	var stopTimer *time.Timer
	stoppingNow := false
	exitCode := uint32(0)
	stop := func(code uint32) {
		if stoppingNow {
			return
		}
		stoppingNow = true
		exitCode = code
		cancel()
		if process != nil {
			go process.Stop()
		}
		state = svc.Status{State: svc.StopPending, CheckPoint: 1, WaitHint: uint32(stopWait.Milliseconds())}
		statuses <- state
		stopTimer = time.NewTimer(stopWait)
		stopping = stopTimer.C
	}
	defer func() {
		if stopTimer != nil {
			stopTimer.Stop()
		}
	}()
	for {
		select {
		case result := <-ready:
			ready = nil
			startTimer.Stop()
			if result.process == nil {
				if stoppingNow {
					return exitCode != 0, exitCode
				}
				var detail startupError
				if errors.As(result.err, &detail) {
					return true, detail.code
				}
				return true, exitStart
			}
			process = result.process
			done := make(chan winjob.Result, 1)
			finished = done
			if stoppingNow || result.err != nil {
				go func() { done <- process.Stop() }()
				if !stoppingNow {
					stop(exitStart)
				}
			} else {
				go func() { done <- process.Wait() }()
				state = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
				statuses <- state
			}
		case result := <-finished:
			if result.Err != nil {
				return true, exitCleanup
			}
			if stoppingNow {
				return exitCode != 0, exitCode
			}
			return true, exitUnexpected
		case request, ok := <-controls:
			if !ok {
				controls = nil
				stop(exitControlLost)
				continue
			}
			switch request.Cmd {
			case svc.Stop, svc.Shutdown:
				stop(0)
			case svc.Interrogate:
				statuses <- state
			}
		case <-startTimer.C:
			if !stoppingNow {
				stop(exitTimeout)
			}
		case <-stopping:
			return true, exitTimeout
		}
	}
}
