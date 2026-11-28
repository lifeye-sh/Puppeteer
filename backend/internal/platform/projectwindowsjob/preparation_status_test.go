package projectwindowsjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"testing"
	"time"
)

func expiredPreparation(t *testing.T, state string) (Scope, PrepareRequest, []byte, *memoryStore, *memoryPreparation, *fakePreparation) {
	t.Helper()
	s, q, data, jobs, store, d := prepareFixture(t)
	q.Files.IssuedAt = time.Now().UTC().Add(-2 * time.Minute)
	q.Files.Deadline = q.Files.IssuedAt.Add(time.Minute)
	d.q.Files = q.Files
	p := Preparation{Version: 1, Scope: s, Files: q.Files, RequestSHA256: digest(q), State: state, Phase: "staging", StartedAt: q.Files.IssuedAt.Add(time.Second)}
	if state == "ready" {
		p.Phase = "complete"
		p.Candidate = &d.q.Desired.Publication.Source
		p.Publication = &d.q.Desired.Publication
		p.Desired = &d.q.Desired
		finished := q.Files.IssuedAt.Add(2 * time.Second)
		p.FinishedAt = &finished
	}
	if e := p.validate(s); e != nil {
		t.Fatal(e)
	}
	if e := store.savePreparation(p); e != nil {
		t.Fatal(e)
	}
	return s, q, data, jobs, store, d
}

func replacementPreparation(s Scope, q PrepareRequest) (PrepareRequest, Request) {
	q.Files.Binding.RequestID = uuid.NewString()
	q.Files.Binding.RunID = uuid.NewString()
	q.Files.Binding.StepID = uuid.NewString()
	q.Files.Binding.LeaseEpoch++
	q.Files.IssuedAt = time.Now().UTC().Add(-time.Second)
	q.Files.Deadline = q.Files.IssuedAt.Add(time.Minute)
	execution := Request{Files: q.Files}
	setVersion(s, &execution)
	return q, execution
}

func TestExpiredPreparationAbandonmentAndNewLease(t *testing.T) {
	for _, state := range []string{"preparing", "unknown", "ready"} {
		t.Run(state, func(t *testing.T) {
			s, q, data, jobs, store, d := expiredPreparation(t, state)
			ctx := context.Background()
			beforeJobs := bytes.Clone(jobs.raw)
			status, e := inspectPreparation(ctx, s, q.Query(), jobs, store, allow)
			want := state
			if state == "preparing" {
				want = "unknown"
			}
			if e != nil || status.State != want {
				t.Fatal(status, e)
			}
			encoded, _ := json.Marshal(status)
			for _, private := range []string{s.PublicationRoot, s.Binding.ReaderSID, "never-persist-this-value", "--config"} {
				if strings.Contains(string(encoded), private) {
					t.Fatal("private data in status")
				}
			}
			status, e = abandonPreparation(ctx, s, q.Query(), jobs, store, allow)
			if e != nil || status.State != "abandoned" || status.AbandonedAt == nil || status.AbandonedAt.Before(q.Files.Deadline) || len(d.calls) != 0 || !bytes.Equal(beforeJobs, jobs.raw) {
				t.Fatal(status, e, d.calls)
			}
			saves := store.saves
			again, e := abandonPreparation(ctx, s, q.Query(), jobs, store, allow)
			if e != nil || !again.AbandonedAt.Equal(*status.AbandonedAt) || store.saves != saves {
				t.Fatal("non-idempotent abandonment", again, e)
			}
			p, e := store.loadPreparation()
			if e != nil || p.validate(s) != nil || !errors.Is(preparationAllowsExecution(p, d.q), ErrConflict) {
				t.Fatal("abandoned preparation executable", p, e)
			}
			next, version := replacementPreparation(s, q)
			d.q = version
			stale := next
			stale.Files.Binding.LeaseEpoch = q.Files.Binding.LeaseEpoch
			if _, e = prepare(ctx, s, stale, data, jobs, store, d, allow); !errors.Is(e, ErrConflict) || len(d.calls) != 0 {
				t.Fatal("old lease passed fence", e, d.calls)
			}
			ready, e := prepare(ctx, s, next, data, jobs, store, d, allow)
			if e != nil {
				t.Fatal("new preparation blocked", e)
			}
			if _, e = abandonPreparation(ctx, s, q.Query(), jobs, store, allow); !errors.Is(e, ErrConflict) {
				t.Fatal("stale recovery replaced new attempt", e)
			}
			result, e := apply(ctx, s, ready, jobs, &fakeDriver{}, allow)
			if e != nil || result.State != projectrunner.Succeeded {
				t.Fatal("replacement execution", result, e)
			}
		})
	}
}

func TestPreparationRecoveryRefusesActiveLeaseOrAdmittedExecution(t *testing.T) {
	s, q, _, jobs, store, d := expiredPreparation(t, "ready")
	ctx := context.Background()
	p, _ := store.loadPreparation()
	active := q
	active.Files.Deadline = time.Now().UTC().Add(time.Minute)
	p.Files = active.Files
	p.RequestSHA256 = digest(active)
	if e := store.savePreparation(p); e != nil {
		t.Fatal(e)
	}
	raw := bytes.Clone(store.raw)
	if _, e := abandonPreparation(ctx, s, active.Query(), jobs, store, allow); !errors.Is(e, ErrConflict) || !bytes.Equal(raw, store.raw) {
		t.Fatal("active lease canceled", e)
	}
	p.Files = q.Files
	p.RequestSHA256 = digest(q)
	if e := store.savePreparation(p); e != nil {
		t.Fatal(e)
	}
	record := Record{Request: d.q, RequestSHA256: digest(d.q), State: projectrunner.Running, Steps: []Step{}, StartedAt: q.Files.IssuedAt.Add(time.Second)}
	view := View{Scope: s, Epoch: q.Files.Binding.LeaseEpoch, Records: []Record{record}}
	if e := view.validate(s); e != nil {
		t.Fatal(e)
	}
	if e := jobs.save(view); e != nil {
		t.Fatal(e)
	}
	raw = bytes.Clone(store.raw)
	if _, e := abandonPreparation(ctx, s, q.Query(), jobs, store, allow); !errors.Is(e, ErrConflict) || !bytes.Equal(raw, store.raw) {
		t.Fatal("admitted execution unfenced", e)
	}
	status, e := inspectPreparation(ctx, s, q.Query(), jobs, store, allow)
	if e != nil || status.ExecutionState != projectrunner.Unknown {
		t.Fatal(status, e)
	}
}

func TestPreparationRecoveryAuthorizationAndWriteFailure(t *testing.T) {
	s, q, _, jobs, store, _ := expiredPreparation(t, "unknown")
	ctx := context.Background()
	before := bytes.Clone(store.raw)
	for _, operation := range []func(context.Context, Scope, PreparationQuery, storage, preparationStore, func(context.Context) error) (PreparationStatus, error){inspectPreparation, abandonPreparation} {
		checks := 0
		_, e := operation(ctx, s, q.Query(), jobs, store, func(context.Context) error {
			checks++
			if checks == 2 {
				return projectrunner.ErrDenied
			}
			return nil
		})
		if !errors.Is(e, projectrunner.ErrDenied) || !bytes.Equal(before, store.raw) {
			t.Fatal("authorization loss not honored", e)
		}
	}
	changed := q.Query()
	changed.RequestSHA256 = strings.Repeat("0", 64)
	if _, e := abandonPreparation(ctx, s, changed, jobs, store, allow); !errors.Is(e, ErrConflict) {
		t.Fatal("substitution", e)
	}
	store.failAt = store.saves + 1
	if _, e := abandonPreparation(ctx, s, q.Query(), jobs, store, allow); !errors.Is(e, ErrUnknown) || !bytes.Equal(before, store.raw) {
		t.Fatal("write failure hidden", e)
	}
	store.failAt = 0
	if _, e := abandonPreparation(ctx, s, q.Query(), jobs, store, allow); e != nil {
		t.Fatal(e)
	}
}

func TestPreparationAbandonedMetadataValidation(t *testing.T) {
	s, q, _, jobs, store, _ := expiredPreparation(t, "unknown")
	if _, e := abandonPreparation(context.Background(), s, q.Query(), jobs, store, allow); e != nil {
		t.Fatal(e)
	}
	p, _ := store.loadPreparation()
	p.AbandonedAt = nil
	if p.validate(s) == nil {
		t.Fatal("missing abandonment proof")
	}
	p, _ = store.loadPreparation()
	early := q.Files.Deadline.Add(-time.Millisecond)
	p.AbandonedAt = &early
	if p.validate(s) == nil {
		t.Fatal("premature abandonment")
	}
	p, _ = store.loadPreparation()
	p.State = "unknown"
	if p.validate(s) == nil {
		t.Fatal("ambiguous state")
	}
}

func TestPreparationRefusesReusedExecutionRequestID(t *testing.T) {
	s, q, data, jobs, store, d := prepareFixture(t)
	ready, e := prepare(context.Background(), s, q, data, jobs, store, d, allow)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = apply(context.Background(), s, ready, jobs, &fakeDriver{}, allow); e != nil {
		t.Fatal(e)
	}
	// A legacy execution can exist without a preparation slot. Its request ID
	// must still never be admitted again with a new revision or lease.
	store.raw = nil
	q.Files.ExpectedRevision++
	q.Files.Binding.LeaseEpoch++
	d.calls = nil
	if _, e = prepare(context.Background(), s, q, data, jobs, store, d, allow); !errors.Is(e, ErrConflict) || len(d.calls) != 0 || store.raw != nil {
		t.Fatal("reused execution ID admitted", e, d.calls)
	}
}
