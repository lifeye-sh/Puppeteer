package projectwindowsjob

import (
	"bytes"
	"context"
	"errors"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectscm"
	"reflect"
	"testing"
	"time"
)

type fakeRecovery struct {
	version            *Version
	snapshot           projectscm.Snapshot
	healthErr, errorAt error
	fail               string
	calls              []string
	after              func(string)
}

func (d *fakeRecovery) call(name string) error {
	d.calls = append(d.calls, name)
	if d.after != nil {
		d.after(name)
	}
	if d.fail == name {
		return d.errorAt
	}
	return nil
}
func (d *fakeRecovery) InspectVersion(_ context.Context, v Version) (projectscm.Snapshot, error) {
	if e := d.call("inspect"); e != nil {
		return projectscm.Snapshot{}, e
	}
	if d.version == nil {
		return projectscm.Snapshot{}, errServiceAbsent
	}
	if !reflect.DeepEqual(v.Spec, d.version.Spec) {
		return projectscm.Snapshot{}, projectscm.ErrConflict
	}
	return d.snapshot, nil
}
func (d *fakeRecovery) Verify(context.Context, Version) error   { return d.call("verify") }
func (d *fakeRecovery) Identity(context.Context, Version) error { return d.call("identity") }
func (d *fakeRecovery) Health(context.Context, Version) error {
	if e := d.call("health"); e != nil {
		return e
	}
	return d.healthErr
}

func interruptedExecution(t *testing.T) (Scope, Request, *memoryStore, *fakeRecovery) {
	t.Helper()
	s, q, store := fixture(t)
	q.Files.IssuedAt = time.Now().UTC().Add(-2 * time.Minute)
	q.Files.Deadline = q.Files.IssuedAt.Add(time.Minute)
	r := Record{Request: q, RequestSHA256: digest(q), State: projectrunner.Unknown, Steps: []Step{{"install_candidate", "running"}}, StartedAt: q.Files.IssuedAt.Add(time.Second), Reason: "operation_unconfirmed"}
	j := View{Scope: s, Epoch: q.Files.Binding.LeaseEpoch, Records: []Record{r}}
	if e := j.validate(s); e != nil {
		t.Fatal(e)
	}
	if e := store.save(j); e != nil {
		t.Fatal(e)
	}
	d := &fakeRecovery{version: &q.Desired, snapshot: projectscm.Snapshot{State: "running", ProcessID: 42}}
	return s, q, store, d
}

func TestExecutionRecoveryObservesWithoutReplayingAndAllowsNextLease(t *testing.T) {
	for _, state := range []string{"healthy", "unhealthy", "stopped", "absent"} {
		t.Run(state, func(t *testing.T) {
			s, q, store, d := interruptedExecution(t)
			switch state {
			case "unhealthy":
				d.healthErr = projectprocess.ErrHealth
			case "stopped":
				d.snapshot = projectscm.Snapshot{State: "stopped"}
			case "absent":
				d.version = nil
			}
			recovered, e := recoverExecution(context.Background(), s, q.Query(), store, d, allow)
			if e != nil || recovered.State != projectrunner.Failed || recovered.Reason != "interrupted_verified" || recovered.Resolution == nil {
				t.Fatal(recovered, e)
			}
			if recovered.Steps[0].State != "running" {
				t.Fatal("invented historical completion")
			}
			if state == "healthy" && (recovered.Current == nil || recovered.Resolution.Health != "healthy") {
				t.Fatal(recovered)
			}
			if state != "healthy" && recovered.Current != nil {
				t.Fatal("invented healthy version")
			}
			count := len(d.calls)
			saves := store.saves
			duplicate, e := recoverExecution(context.Background(), s, q.Query(), store, d, allow)
			if e != nil || !reflect.DeepEqual(duplicate, recovered) || len(d.calls) != count || store.saves != saves {
				t.Fatal("recovery replay", e, d.calls)
			}
			nextRequest := next(s, q)
			nextRequest.Files.IssuedAt = time.Now().UTC().Add(-time.Second)
			nextRequest.Files.Deadline = nextRequest.Files.IssuedAt.Add(time.Minute)
			result, e := apply(context.Background(), s, nextRequest, store, &fakeDriver{installed: recovered.Installed}, allow)
			if e != nil || result.State != projectrunner.Succeeded {
				t.Fatal("recovery did not release execution revision", result, e)
			}
		})
	}
}

func TestExecutionRecoveryRejectsDriftAndIncompleteObservation(t *testing.T) {
	for _, mode := range []string{"foreign-definition", "access-error", "artifact-change", "identity-change", "health-error", "pending", "pid-change", "permission-loss"} {
		t.Run(mode, func(t *testing.T) {
			s, q, store, d := interruptedExecution(t)
			before := bytes.Clone(store.raw)
			denied := false
			switch mode {
			case "foreign-definition":
				d.fail = "inspect"
				d.errorAt = projectscm.ErrConflict
			case "access-error":
				d.fail = "inspect"
				d.errorAt = errors.New("unreadable service")
			case "artifact-change":
				d.fail = "verify"
				d.errorAt = ErrConflict
			case "identity-change":
				d.fail = "identity"
				d.errorAt = ErrConflict
			case "health-error":
				d.healthErr = errors.New("unknown health result")
			case "pending":
				d.snapshot.State = "start_pending"
			case "pid-change":
				d.after = func(name string) {
					if name == "health" {
						d.snapshot.ProcessID++
					}
				}
			case "permission-loss":
				d.after = func(name string) {
					if name == "health" {
						denied = true
					}
				}
			}
			_, e := recoverExecution(context.Background(), s, q.Query(), store, d, func(context.Context) error {
				if denied {
					return projectrunner.ErrDenied
				}
				return nil
			})
			if e == nil || !bytes.Equal(before, store.raw) {
				t.Fatal("unproven recovery persisted", e)
			}
		})
	}
}

func TestExecutionRecoveryFindsPreviousOwnedVersion(t *testing.T) {
	s, first, store, d := interruptedExecution(t)
	finished := first.Files.IssuedAt.Add(2 * time.Second)
	previous := Record{Request: first, RequestSHA256: digest(first), State: projectrunner.Succeeded, Steps: []Step{{"install_candidate", "succeeded"}, {"verify_identity", "succeeded"}, {"start_candidate", "succeeded"}, {"health_candidate", "succeeded"}}, Current: &first.Desired, Installed: &first.Desired, StartedAt: first.Files.IssuedAt.Add(time.Second), FinishedAt: &finished, Reason: "healthy"}
	second := next(s, first)
	interrupted := Record{Request: second, RequestSHA256: digest(second), State: projectrunner.Unknown, Steps: []Step{{"stop_previous", "succeeded"}, {"install_candidate", "running"}}, Current: &first.Desired, Installed: &first.Desired, StartedAt: first.Files.IssuedAt.Add(3 * time.Second), Reason: "operation_unconfirmed"}
	j := View{Scope: s, Epoch: second.Files.Binding.LeaseEpoch, Records: []Record{previous, interrupted}}
	if e := j.validate(s); e != nil {
		t.Fatal(e)
	}
	if e := store.save(j); e != nil {
		t.Fatal(e)
	}
	recovered, e := recoverExecution(context.Background(), s, second.Query(), store, d, allow)
	if e != nil || !reflect.DeepEqual(recovered.Current, &first.Desired) {
		t.Fatal(recovered, e)
	}
}

func TestExecutionRecoveryWriteFailureAndHistoricalProof(t *testing.T) {
	s, q, store, d := interruptedExecution(t)
	before := bytes.Clone(store.raw)
	store.failAt = store.saves + 1
	if _, e := recoverExecution(context.Background(), s, q.Query(), store, d, allow); !errors.Is(e, ErrUnknown) || !bytes.Equal(before, store.raw) {
		t.Fatal(e)
	}
	store.failAt = 0
	recovered, e := recoverExecution(context.Background(), s, q.Query(), store, d, allow)
	if e != nil {
		t.Fatal(e)
	}
	altered := q.Query()
	altered.RequestSHA256 = digest("other")
	if _, e = recoverExecution(context.Background(), s, altered, store, d, allow); !errors.Is(e, ErrConflict) {
		t.Fatal("request substitution", e)
	}
	for _, mutate := range []func(*Record){
		func(r *Record) { r.State = projectrunner.Succeeded },
		func(r *Record) { r.Current = nil },
		func(r *Record) { r.Resolution.Health = "not_checked" },
		func(r *Record) { r.Resolution.ProcessID = 0 },
		func(r *Record) { r.Resolution.At = q.Files.Deadline.Add(-time.Second) },
	} {
		view, _ := store.load()
		mutate(&view.Records[0])
		if view.validate(s) == nil {
			t.Fatal("invalid recovery proof accepted", recovered)
		}
	}
}

func TestExecutionRecoveryCannotResolveActiveLease(t *testing.T) {
	s, q, store, d := interruptedExecution(t)
	q.Files.Deadline = time.Now().UTC().Add(time.Minute)
	if _, e := recoverExecution(context.Background(), s, q.Query(), store, d, allow); !errors.Is(e, ErrConflict) || len(d.calls) != 0 {
		t.Fatal(e, d.calls)
	}
}
