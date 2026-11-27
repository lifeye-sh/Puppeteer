//go:build linux

package projectservicejob

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"sync"
	"testing"
	"time"
)

func operationFixture(source Record, action string, revision, epoch int64) OperationRequest {
	b := source.Request.Files.Binding
	b.Protocol = OperationStream
	b.RequestID = uuid.NewString()
	b.RunID = uuid.NewString()
	b.StepID = uuid.NewString()
	b.LeaseEpoch = epoch
	now := time.Now().UTC()
	return OperationRequest{Binding: b, UnitID: source.Request.Files.UnitID, Platform: source.Request.Files.Platform, Action: action, SourceRunID: source.Request.Files.Binding.RunID, SourceSHA256: source.RequestSHA256, SourceRevision: source.Revision, DefinitionSHA256: source.Current.Definition.SHA256, ExpectedRevision: revision, IssuedAt: now, Deadline: now.Add(time.Minute)}
}

type fakeOperationDriver struct {
	state               string
	starts, stops       int
	badHealth, failStop bool
	afterStop           func()
}

func (d *fakeOperationDriver) Verify(context.Context, Scope, Version) error { return nil }
func (d *fakeOperationDriver) Inspect(_ context.Context, r projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	s := projectsystemd.Snapshot{Name: r.Identity.ServiceName(), ActiveState: d.state, UnitFileState: "enabled"}
	if d.state == "active" {
		s.MainPID = 7
	}
	return s, nil
}
func (d *fakeOperationDriver) Stop(c context.Context, r projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	d.stops++
	d.state = "inactive"
	if d.afterStop != nil {
		d.afterStop()
	}
	if d.failStop {
		return projectsystemd.Snapshot{}, projectsystemd.ErrUncertain
	}
	return d.Inspect(c, r)
}
func (d *fakeOperationDriver) Start(c context.Context, r projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	d.starts++
	d.state = "active"
	return d.Inspect(c, r)
}
func (d *fakeOperationDriver) Health(context.Context, Version) error {
	if d.badHealth {
		return projectprocess.ErrHealth
	}
	return nil
}

func TestServiceOperationsDeduplicateAndFenceDeployments(t *testing.T) {
	root, s, q, data := fixture(t)
	ctx := context.Background()
	guard := func(context.Context) error { return nil }
	deploy := &fakeDriver{}
	first, e := execute(ctx, root, s, q, data, guard, deploy)
	if e != nil {
		t.Fatal(e)
	}
	stop := operationFixture(first, "stop", 0, 2)
	driver := &fakeOperationDriver{state: "active"}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Go(func() {
			r, e := executeOperation(ctx, root, s, stop, guard, driver)
			if e != nil || r.State != projectrunner.Succeeded || r.ActiveState != "inactive" {
				t.Error(r, e)
			}
		})
	}
	wg.Wait()
	if driver.stops != 1 {
		t.Fatal("duplicate stop", driver.stops)
	}
	changed := stop
	changed.Action = "restart"
	if _, e = executeOperation(ctx, root, s, changed, guard, driver); !errors.Is(e, ErrConflict) {
		t.Fatal("changed replay", e)
	}
	second := next(q, 1, data)
	if _, e = execute(ctx, root, s, second, data, guard, deploy); !errors.Is(e, ErrConflict) {
		t.Fatal("old deployment epoch accepted", e)
	}
	second.Files.Binding.LeaseEpoch = 3
	nextRecord, e := execute(ctx, root, s, second, data, guard, deploy)
	if e != nil {
		t.Fatal(e)
	}
	stale := operationFixture(first, "restart", 1, 4)
	if _, e = executeOperation(ctx, root, s, stale, guard, driver); !errors.Is(e, ErrConflict) {
		t.Fatal("old deployment operated", e)
	}
	restart := operationFixture(nextRecord, "restart", 1, 4)
	done, e := executeOperation(ctx, root, s, restart, guard, driver)
	if e != nil || done.State != projectrunner.Succeeded || driver.starts != 1 || driver.stops != 2 {
		t.Fatal(done, e)
	}
	driver.badHealth = true
	failed, e := executeOperation(ctx, root, s, operationFixture(nextRecord, "start", 2, 5), guard, driver)
	if e != nil || failed.State != projectrunner.Failed || failed.Reason != "health_failed" {
		t.Fatal(failed, e)
	}
	view, e := Inspect(ctx, root, s)
	if e != nil || view.Epoch != 5 || view.Revision != 2 || view.OperationRevision != 3 {
		t.Fatal(view, e)
	}
}
func TestServiceOperationUnknownBlocksEveryWriter(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(map[bool]string{false: "uncertain-effect", true: "revoked-after-effect"}[revoke], func(t *testing.T) {
			root, s, q, data := fixture(t)
			ctx := context.Background()
			denied := false
			guard := func(context.Context) error {
				if denied {
					return projectrunner.ErrDenied
				}
				return nil
			}
			first, e := execute(ctx, root, s, q, data, guard, &fakeDriver{})
			if e != nil {
				t.Fatal(e)
			}
			op := operationFixture(first, "restart", 0, 2)
			d := &fakeOperationDriver{state: "active", failStop: !revoke}
			if revoke {
				d.afterStop = func() { denied = true }
			}
			r, e := executeOperation(ctx, root, s, op, guard, d)
			if !errors.Is(e, ErrUnknown) || r.State != projectrunner.Unknown || d.starts != 0 {
				t.Fatal(r, e)
			}
			denied = false
			if _, e = executeOperation(ctx, root, s, op, guard, d); !errors.Is(e, ErrUnknown) {
				t.Fatal("replayed unknown", e)
			}
			if _, e = executeOperation(ctx, root, s, operationFixture(first, "start", 1, 3), guard, d); !errors.Is(e, ErrUnknown) {
				t.Fatal("unresolved action bypassed", e)
			}
			nextQ := next(q, 1, data)
			nextQ.Files.Binding.LeaseEpoch = 3
			if _, e = execute(ctx, root, s, nextQ, data, guard, &fakeDriver{}); !errors.Is(e, ErrUnknown) {
				t.Fatal("deployment bypassed unresolved action", e)
			}
			view, e := Inspect(ctx, root, s)
			if e != nil || len(view.Operations) != 1 || view.Operations[0].State != projectrunner.Unknown || view.Revision != 1 {
				t.Fatal(view, e)
			}
		})
	}
}
