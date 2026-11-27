package projectwindowsjob

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectscm"
	"testing"
	"time"
)

type operationFixture struct {
	*fakeRecovery
	starts, stops int
}

func (d *operationFixture) Start(context.Context, Version) error {
	d.starts++
	d.snapshot = projectscm.Snapshot{State: "running", ProcessID: 44}
	return nil
}
func (d *operationFixture) Stop(context.Context, Version) error {
	d.stops++
	d.snapshot = projectscm.Snapshot{State: "stopped"}
	return nil
}
func TestWindowsServiceOperationsPersistAndReconcile(t *testing.T) {
	ctx := context.Background()
	s, _, q, jobs, preps := preparedFixture(t)
	rec, e := executePrepared(ctx, s, q, jobs, preps, &fakeDriver{}, allow)
	if e != nil {
		t.Fatal(e)
	}
	d := &operationFixture{fakeRecovery: &fakeRecovery{version: rec.Current, snapshot: projectscm.Snapshot{State: "running", ProcessID: 44}}}
	epoch := q.Preparation.Files.Binding.LeaseEpoch
	for _, action := range []string{"stop", "start", "restart"} {
		epoch++
		m := executionMessage(s, q, OperationStream)
		o := Operation{ID: uuid.NewString(), ActorID: uuid.NewString(), Action: action, LeaseEpoch: epoch, IssuedAt: m.IssuedAt, Deadline: m.Deadline}
		m.Operation = &o
		r, e := operate(ctx, s, m, jobs, d, allow)
		if e != nil || r.Operation.State != "succeeded" {
			t.Fatal(action, e)
		}
		if _, e = NewExecutionReceipt(s, m, r, time.Now().UTC()); e != nil {
			t.Fatal(e)
		}
		changes := d.starts + d.stops
		if _, e = operate(ctx, s, m, jobs, d, allow); e != nil || changes != d.starts+d.stops {
			t.Fatal("operation replay", e)
		}
		if j, e := jobs.load(); e != nil || j.validate(s) != nil {
			t.Fatal("invalid persisted operation", e)
		}
	}
	epoch++
	m := executionMessage(s, q, OperationStream)
	o := Operation{ID: uuid.NewString(), ActorID: uuid.NewString(), Action: "restart", LeaseEpoch: epoch, IssuedAt: m.IssuedAt, Deadline: m.Deadline}
	m.Operation = &o
	// Model an Agent disconnect immediately after its durable intent write.
	guard := func(context.Context) error {
		j, _ := jobs.load()
		if len(j.Operations) > 3 {
			return errors.New("disconnected")
		}
		return nil
	}
	if _, e = operate(ctx, s, m, jobs, d, guard); e == nil {
		t.Fatal("revoked operation continued")
	}
	if _, e = operate(ctx, s, m, jobs, d, allow); !errors.Is(e, ErrUnknown) {
		t.Fatal("replayed unconfirmed action", e)
	}
	j, _ := jobs.load()
	if j.operationAllowsLease(epoch + 1) {
		t.Fatal("unknown did not fence releases")
	}
	// Move the fixture clock beyond expiry without changing the source binding.
	old := &j.Operations[len(j.Operations)-1].Operation
	old.IssuedAt = old.IssuedAt.Add(-3 * time.Minute)
	old.Deadline = old.Deadline.Add(-3 * time.Minute)
	o = *old
	if e = jobs.save(j); e != nil {
		t.Fatal(e)
	}
	resolve := executionMessage(s, q, OperationResolveStream)
	resolve.Operation = &o
	changes := d.starts + d.stops
	got, e := operate(ctx, s, resolve, jobs, d, allow)
	if e != nil || got.Operation.Reason != "interrupted_verified" || changes != d.starts+d.stops {
		t.Fatal(got.Operation, e)
	}
	if _, e = NewExecutionReceipt(s, resolve, got, time.Now().UTC()); e != nil {
		t.Fatal(e)
	}
}
