package projectwindowsjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectrunner"
	"testing"
	"time"
)

func recoveryControl(s Scope, q PrepareRequest, kind string) PreparationControl {
	hash, _ := s.Digest()
	now := time.Now().UTC()
	return PreparationControl{Type: kind, ConnectionEpoch: 1, ScopeSHA256: hash, QueryID: uuid.NewString(), Query: q.Query(), IssuedAt: now.Add(-time.Second), Deadline: now.Add(10 * time.Second)}
}

func TestPreparationNotReceivedDurableFence(t *testing.T) {
	s, q, data, jobs, store, d := expiredPreparation(t, "unknown")
	store.raw = nil
	ctx := context.Background()
	before := bytes.Clone(jobs.raw)
	status, err := abandonPreparation(ctx, s, q.Query(), jobs, store, allow)
	if err != nil || status.State != "abandoned" || status.Phase != "not_received" || !status.StartedAt.IsZero() || !bytes.Equal(before, jobs.raw) || len(d.calls) != 0 {
		t.Fatal(status, err)
	}
	raw := bytes.Clone(store.raw)
	if _, err = abandonPreparation(ctx, s, q.Query(), jobs, store, allow); err != nil || !bytes.Equal(raw, store.raw) {
		t.Fatal("tombstone changed", err)
	}
	got, err := inspectPreparation(ctx, s, q.Query(), jobs, store, allow)
	if err != nil || got.Phase != "not_received" {
		t.Fatal(got, err)
	}
	control := recoveryControl(s, q, PreparationAbandonStream)
	receipt := PreparationControlReceipt{Type: control.Type, QueryID: control.QueryID, ConnectionEpoch: 1, ScopeSHA256: control.ScopeSHA256, ObservedAt: time.Now().UTC(), Status: got}
	encoded, _ := json.Marshal(receipt)
	if _, err = DecodePreparationControlReceipt(encoded, s, control); err != nil {
		t.Fatal(err)
	}
	if _, err = receipt.Execution(s, control); err == nil {
		t.Fatal("tombstone recovered as executable")
	}
	p, _ := store.loadPreparation()
	for _, mutate := range []func(*Preparation){
		func(p *Preparation) { p.State = "ready" },
		func(p *Preparation) { p.StartedAt = q.Files.IssuedAt },
		func(p *Preparation) { p.FinishedAt = p.AbandonedAt },
		func(p *Preparation) { p.Desired = &d.q.Desired },
		func(p *Preparation) { p.AbandonedAt = nil },
	} {
		bad := p
		mutate(&bad)
		if bad.validate(s) == nil {
			t.Fatal("invalid tombstone accepted")
		}
	}
	next, version := replacementPreparation(s, q)
	d.q = version
	stale := next
	stale.Files.Binding.LeaseEpoch = q.Files.Binding.LeaseEpoch
	if _, err = prepare(ctx, s, stale, data, jobs, store, d, allow); !errors.Is(err, ErrConflict) || len(d.calls) != 0 {
		t.Fatal("stale lease admitted", err)
	}
	if _, err = prepare(ctx, s, next, data, jobs, store, d, allow); err != nil {
		t.Fatal("new lease blocked", err)
	}
}

func TestPreparationNotReceivedRefusesUncertainOrChangedState(t *testing.T) {
	for _, kind := range []string{"active", "revision", "epoch", "denied", "disk", "corrupt", "prior-unknown", "prior-ready", "newer"} {
		t.Run(kind, func(t *testing.T) {
			initial := "unknown"
			if kind == "prior-ready" {
				initial = "ready"
			}
			s, q, _, jobs, store, _ := expiredPreparation(t, initial)
			p, _ := store.loadPreparation()
			store.raw = nil
			authorize := allow
			switch kind {
			case "active":
				q.Files.Deadline = time.Now().UTC().Add(time.Minute)
			case "revision":
				q.Files.ExpectedRevision++
			case "epoch":
				j, _ := jobs.load()
				j.Epoch = q.Files.Binding.LeaseEpoch
				if err := jobs.save(j); err != nil {
					t.Fatal(err)
				}
			case "denied":
				authorize = func(context.Context) error { return projectrunner.ErrDenied }
			case "disk":
				store.failAt = store.saves + 1
			case "corrupt":
				store.raw = []byte("{")
			case "prior-unknown", "prior-ready", "newer":
				if err := store.savePreparation(p); err != nil {
					t.Fatal(err)
				}
				q.Files.Binding.RequestID = uuid.NewString()
				if kind != "newer" {
					q.Files.Binding.LeaseEpoch++
				}
			}
			before := bytes.Clone(store.raw)
			if _, err := abandonPreparation(context.Background(), s, q.Query(), jobs, store, authorize); err == nil || !bytes.Equal(before, store.raw) {
				t.Fatal("uncertain state overwritten", err)
			}
		})
	}
}

func TestPreparationNotReceivedAfterPreviousAttempt(t *testing.T) {
	for _, state := range []string{"abandoned", "succeeded"} {
		t.Run(state, func(t *testing.T) {
			s, q, data, jobs, store, d := expiredPreparation(t, "ready")
			if state == "abandoned" {
				if _, err := abandonPreparation(context.Background(), s, q.Query(), jobs, store, allow); err != nil {
					t.Fatal(err)
				}
			} else {
				// Create a terminal history through the real state machine, then expire
				// only the next never-received request.
				store.raw = nil
				next, version := replacementPreparation(s, q)
				q = next
				d.q = version
				ready, err := prepare(context.Background(), s, q, data, jobs, store, d, allow)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = apply(context.Background(), s, ready, jobs, &fakeDriver{}, allow); err != nil {
					t.Fatal(err)
				}
			}
			next, _ := replacementPreparation(s, q)
			if state == "succeeded" {
				next.Files.ExpectedRevision++
			}
			next.Files.IssuedAt = time.Now().UTC().Add(-2 * time.Minute)
			next.Files.Deadline = next.Files.IssuedAt.Add(time.Minute)
			status, err := abandonPreparation(context.Background(), s, next.Query(), jobs, store, allow)
			if err != nil || status.Phase != "not_received" {
				t.Fatal(status, err)
			}
			if _, err = abandonPreparation(context.Background(), s, q.Query(), jobs, store, allow); err == nil {
				t.Fatal("old recovery replaced tombstone")
			}
		})
	}
}

func TestPreparationReadyRecoveryBindsExecutionEvidence(t *testing.T) {
	s, q, data, jobs, store, d := prepareFixture(t)
	prepared, err := prepare(context.Background(), s, q, data, jobs, store, d, allow)
	if err != nil {
		t.Fatal(err)
	}
	count := len(d.calls)
	status, err := inspectPreparation(context.Background(), s, q.Query(), jobs, store, allow)
	if err != nil || len(d.calls) != count {
		t.Fatal("status caused native effects", err)
	}
	control := recoveryControl(s, q, PreparationStatusStream)
	r := PreparationControlReceipt{Type: control.Type, QueryID: control.QueryID, ConnectionEpoch: 1, ScopeSHA256: control.ScopeSHA256, ObservedAt: time.Now().UTC(), Status: status}
	execution, err := r.Execution(s, control)
	if err != nil || execution.ConfigSHA256 != prepared.Desired.ConfigSHA256 || execution.ManifestSHA256 != prepared.Desired.Publication.ManifestSHA256 || execution.Preparation != q.Query() {
		t.Fatal(execution, err)
	}
	for _, mutate := range []func(*PreparationControlReceipt){
		func(r *PreparationControlReceipt) { r.Status.ConfigSHA256 = "" },
		func(r *PreparationControlReceipt) { r.Status.ManifestSHA256 = "" },
		func(r *PreparationControlReceipt) { r.Status.ExecutionState = projectrunner.Unknown },
		func(r *PreparationControlReceipt) { r.Type = "project-windows.prepare.status.v1" },
	} {
		bad := r
		mutate(&bad)
		if _, err = bad.Execution(s, control); err == nil {
			t.Fatal("invalid executable evidence")
		}
	}
	result, err := executePrepared(context.Background(), s, execution, jobs, store, &fakeDriver{}, allow)
	if err != nil || result.State != projectrunner.Succeeded {
		t.Fatal(result, err)
	}
	status, err = inspectPreparation(context.Background(), s, q.Query(), jobs, store, allow)
	r.Status = status
	r.ObservedAt = time.Now().UTC()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Execution(s, control); err == nil {
		t.Fatal("consumed preparation recovered as fresh")
	}
}
