package projectrunner

import "time"

type State string

const (
	Queued    State = "queued"
	Running   State = "running"
	Succeeded State = "succeeded"
	Failed    State = "failed"
	Cancelled State = "cancelled"
	Unknown   State = "unknown"
)

// Attempt is an immutable transition value, NOT a durable or concurrent runner.
// The caller must persist each returned value with a CAS and resource lock.
// Begin MUST be committed before any transport send. A crash after that commit
// is unknown, even when the caller suspects that no bytes reached the target.
type Attempt struct {
	request      Request
	state        State
	reason       string
	startedAt    time.Time
	endedAt      time.Time
	resultSHA256 string
}

func NewAttempt(r Request) (Attempt, error) {
	if err := r.Validate(); err != nil {
		return Attempt{}, err
	}
	return Attempt{request: r, state: Queued}, nil
}
func (a Attempt) State() State                 { return a.state }
func (a Attempt) Request() Request             { return a.request }
func (a Attempt) StartedAt() time.Time         { return a.startedAt }
func (a Attempt) EndedAt() time.Time           { return a.endedAt }
func (a Attempt) Reason() string               { return a.reason }
func (a Attempt) ResultSHA256() string         { return a.resultSHA256 }
func (a Attempt) RequiresReconciliation() bool { return a.state == Unknown }
func (a Attempt) BlocksConflictingWork() bool  { return a.state == Running || a.state == Unknown }

func (a Attempt) Begin(now time.Time, grant Grant, capability Capability) (Attempt, error) {
	if a.state != Queued {
		return a, ErrTransition
	}
	if err := a.request.Authorize(now, grant, capability); err != nil {
		return a, err
	}
	a.state, a.startedAt = Running, now
	return a, nil
}

// Cancel only proves cancellation while still queued. After Begin it cannot
// assert that a remote operation stopped, and preserves conflict exclusion.
func (a Attempt) Cancel(now time.Time) (Attempt, error) {
	if now.Before(a.request.IssuedAt) || now.Before(a.startedAt) {
		return a, ErrInvalid
	}
	switch a.state {
	case Queued:
		a.state, a.reason = Cancelled, "cancelled_before_dispatch"
	case Running:
		a.state, a.reason = Unknown, "cancel_requested_after_dispatch"
	default:
		return a, ErrTransition
	}
	a.endedAt = now
	return a, nil
}

// Lost covers timeout, disconnect, lease loss and controller restart. It never
// requeues a potentially dispatched attempt. Reconciliation needs a separate
// durable workflow that retains the unknown event; it is not implemented here.
func (a Attempt) Lost(now time.Time) (Attempt, error) {
	if a.state != Running {
		return a, ErrTransition
	}
	if now.Before(a.startedAt) {
		return a, ErrInvalid
	}
	a.state, a.reason, a.endedAt = Unknown, "dispatch_result_unknown", now
	return a, nil
}

// Complete requires a fresh authorization check and matching authenticated
// receipt. Invalid/stale results never change the attempt. A caller unable to
// obtain a valid result must persist Lost, retaining the conflicting lock.
func (a Attempt) Complete(now time.Time, grant Grant, capability Capability, receipt Receipt) (Attempt, error) {
	if a.state != Running {
		return a, ErrTransition
	}
	if err := a.request.Authorize(now, grant, capability); err != nil {
		return a, err
	}
	if err := receipt.Validate(a.request); err != nil {
		return a, err
	}
	if now.Before(a.startedAt) || receipt.StartedAt.Before(a.startedAt) || receipt.FinishedAt.After(now) {
		return a, ErrInvalid
	}
	a.state, a.reason, a.endedAt = receipt.State, receipt.FailureCode, now
	a.resultSHA256 = receiptDigest(receipt)
	return a, nil
}
