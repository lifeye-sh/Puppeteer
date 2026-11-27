package projectwindowsjob

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"testing"
	"time"
)

func preparedFixture(t *testing.T) (Scope, PrepareRequest, PreparedExecution, *memoryStore, *memoryPreparation) {
	t.Helper()
	s, q, data, jobs, preps, d := prepareFixture(t)
	r, err := prepare(context.Background(), s, q, data, jobs, preps, d, allow)
	if err != nil {
		t.Fatal(err)
	}
	return s, q, PreparedExecution{q.Query(), r.Desired.ConfigSHA256, r.Desired.Publication.ManifestSHA256}, jobs, preps
}
func executionMessage(s Scope, q PreparedExecution, kind string) ExecutionMessage {
	hash, _ := s.Digest()
	issued, deadline := q.Preparation.Files.IssuedAt, q.Preparation.Files.Deadline
	if kind != ExecutionStream {
		issued = time.Now().UTC().Add(-time.Second)
		deadline = issued.Add(15 * time.Second)
	}
	return ExecutionMessage{Type: kind, ConnectionEpoch: 4, ScopeSHA256: hash, QueryID: uuid.NewString(), Request: q, IssuedAt: issued, Deadline: deadline}
}
func TestPreparedExecutionPersistsBindingAndDeduplicatesWithoutPreparationSlot(t *testing.T) {
	s, _, q, jobs, preps := preparedFixture(t)
	d := &fakeDriver{}
	ctx := context.Background()
	r, err := executePrepared(ctx, s, q, jobs, preps, d, allow)
	if err != nil || r.State != projectrunner.Succeeded || r.PreparationSHA256 != q.Preparation.RequestSHA256 {
		t.Fatal(r, err)
	}
	count := len(d.calls)
	preps.raw = nil
	if _, err = executePrepared(ctx, s, q, jobs, preps, d, allow); err != nil || len(d.calls) != count {
		t.Fatal("replayed effect or depended on replaced slot", err)
	}
	stored, err := inspectPreparedExecution(ctx, s, q, jobs, allow)
	if err != nil || stored.PreparationSHA256 != r.PreparationSHA256 {
		t.Fatal(err)
	}
	for _, mutate := range []func(*PreparedExecution){
		func(q *PreparedExecution) { q.Preparation.RequestSHA256 = strings.Repeat("f", 64) },
		func(q *PreparedExecution) { q.ConfigSHA256 = strings.Repeat("f", 64) },
		func(q *PreparedExecution) { q.ManifestSHA256 = strings.Repeat("f", 64) },
		func(q *PreparedExecution) { q.Preparation.Files.Binding.LeaseEpoch++ },
	} {
		bad := q
		mutate(&bad)
		if _, err = executePrepared(ctx, s, bad, jobs, preps, d, allow); err == nil {
			t.Fatal("changed binding accepted")
		}
		if _, err = inspectPreparedExecution(ctx, s, bad, jobs, allow); err == nil {
			t.Fatal("status rebound")
		}
	}
	if len(d.calls) != count {
		t.Fatal("invalid replay reached SCM")
	}
	m := executionMessage(s, q, ExecutionStream)
	receipt, err := NewExecutionReceipt(s, m, r, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(receipt)
	for _, value := range []string{s.PublicationRoot, s.Binding.ReaderSID, "--config", "SECRET"} {
		if strings.Contains(string(raw), value) {
			t.Fatal("receipt leaked service configuration")
		}
	}
	if _, err = DecodeExecutionReceipt(raw, s, m); err != nil {
		t.Fatal(err)
	}
}
func TestPreparedExecutionRequiresMatchingReadySlotBeforeEffects(t *testing.T) {
	for _, kind := range []string{"missing", "unknown", "hash", "config", "legacy", "denied"} {
		t.Run(kind, func(t *testing.T) {
			s, _, q, jobs, preps := preparedFixture(t)
			d := &fakeDriver{}
			guard := allow
			switch kind {
			case "missing":
				preps.raw = nil
			case "unknown":
				p, _ := preps.loadPreparation()
				p.State = "unknown"
				p.FinishedAt = nil
				preps.savePreparation(p)
			case "hash":
				q.Preparation.RequestSHA256 = strings.Repeat("f", 64)
			case "config":
				q.ConfigSHA256 = strings.Repeat("f", 64)
			case "legacy":
				p, _ := preps.loadPreparation()
				_, err := apply(context.Background(), s, Request{Files: p.Files, Desired: *p.Desired}, jobs, &fakeDriver{}, allow)
				if err != nil {
					t.Fatal(err)
				}
			case "denied":
				guard = func(context.Context) error { return projectrunner.ErrDenied }
			}
			if _, err := executePrepared(context.Background(), s, q, jobs, preps, d, guard); err == nil || len(d.calls) != 0 {
				t.Fatal("invalid execution reached SCM", err, d.calls)
			}
		})
	}
}
func TestPreparedExecutionCancellationKeepsUnknownBinding(t *testing.T) {
	s, _, q, jobs, preps := preparedFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &fakeDriver{after: func(step string) {
		if step == "install" {
			cancel()
		}
	}}
	if _, err := executePrepared(ctx, s, q, jobs, preps, d, allow); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	r, err := inspectPreparedExecution(context.Background(), s, q, jobs, allow)
	if err != nil || r.State != projectrunner.Unknown || r.PreparationSHA256 != q.Preparation.RequestSHA256 {
		t.Fatal(r, err)
	}
	count := len(d.calls)
	if _, err = executePrepared(context.Background(), s, q, jobs, preps, d, allow); !errors.Is(err, ErrUnknown) || len(d.calls) != count {
		t.Fatal("replayed unknown operation", err)
	}
	m := executionMessage(s, q, ExecutionStatusStream)
	if _, err = NewExecutionReceipt(s, m, r, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	m = executionMessage(s, q, ExecutionStream)
	if _, err = NewExecutionReceipt(s, m, r, time.Now().UTC()); err == nil {
		t.Fatal("execution returned unknown as terminal receipt")
	}
}
func TestExecutionWireRejectsAlteredReceiptAndExpiredLease(t *testing.T) {
	s, _, q, jobs, preps := preparedFixture(t)
	r, err := executePrepared(context.Background(), s, q, jobs, preps, &fakeDriver{}, allow)
	if err != nil {
		t.Fatal(err)
	}
	m := executionMessage(s, q, ExecutionStream)
	good, err := NewExecutionReceipt(s, m, r, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*ExecutionReceipt){
		func(r *ExecutionReceipt) { r.RequestSHA256 = strings.Repeat("f", 64) }, func(r *ExecutionReceipt) { r.Revision++ }, func(r *ExecutionReceipt) { r.Current = nil }, func(r *ExecutionReceipt) { r.QueryID = uuid.NewString() }, func(r *ExecutionReceipt) { r.ObservedAt = m.Deadline }, func(r *ExecutionReceipt) { r.Reason = "arbitrary" }, func(r *ExecutionReceipt) { r.Steps = []Step{} }, func(r *ExecutionReceipt) {
			r.Resolution = &Resolution{At: time.Now().UTC(), State: "running", ProcessID: 1, Health: "healthy"}
		},
	} {
		bad := good
		mutate(&bad)
		if bad.Validate(s, m) == nil {
			t.Fatal("altered receipt accepted")
		}
	}
	bad := m
	bad.Deadline = bad.Deadline.Add(time.Second)
	if bad.Validate() == nil {
		t.Fatal("extended execution lease")
	}
	if m.Fresh(m.Deadline) == nil {
		t.Fatal("expired execution lease")
	}
	raw, _ := json.Marshal(m)
	raw = append(raw[:len(raw)-1], []byte(`,"queryId":"`+uuid.NewString()+`"}`)...)
	if _, err = DecodeExecutionMessage(raw); err == nil {
		t.Fatal("duplicate query key")
	}
}
func TestPreparedExecutionRecoveryReceiptRemainsInterruptedFailure(t *testing.T) {
	s, original, jobs, d := interruptedExecution(t)
	j, _ := jobs.load()
	j.Records[0].PreparationSHA256 = strings.Repeat("e", 64)
	if err := jobs.save(j); err != nil {
		t.Fatal(err)
	}
	q := PreparedExecution{PreparationQuery{original.Files, strings.Repeat("e", 64)}, original.Desired.ConfigSHA256, original.Desired.Publication.ManifestSHA256}
	r, err := inspectPreparedExecution(context.Background(), s, q, jobs, allow)
	if err != nil {
		t.Fatal(err)
	}
	r, err = recoverExecution(context.Background(), s, r.Request.Query(), jobs, d, allow)
	if err != nil {
		t.Fatal(err)
	}
	m := executionMessage(s, q, ExecutionResolveStream)
	out, err := NewExecutionReceipt(s, m, r, time.Now().UTC())
	if err != nil || out.State != projectrunner.Failed || out.Reason != "interrupted_verified" {
		t.Fatal(out, err)
	}
	out.State = projectrunner.Succeeded
	if out.Validate(s, m) == nil {
		t.Fatal("recovery promoted historical request to success")
	}
}

func TestExecutionWireHealthFailureStopAndRestore(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(map[bool]string{false: "stop", true: "restore"}[restore], func(t *testing.T) {
			s, request, jobs := fixture(t)
			driver := &fakeDriver{}
			if restore {
				if _, err := apply(context.Background(), s, request, jobs, driver, allow); err != nil {
					t.Fatal(err)
				}
				request = next(s, request)
			}
			driver.badHealth = request.Files.ArtifactSHA256
			preparation := strings.Repeat("e", 64)
			r, err := apply(context.Background(), s, request, jobs, driver, allow, preparation)
			if err != nil || r.State != projectrunner.Failed {
				t.Fatal(r, err)
			}
			q := PreparedExecution{PreparationQuery{request.Files, preparation}, request.Desired.ConfigSHA256, request.Desired.Publication.ManifestSHA256}
			m := executionMessage(s, q, ExecutionStream)
			receipt, err := NewExecutionReceipt(s, m, r, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			if restore && receipt.Reason != "health_failed_restored" || !restore && receipt.Reason != "health_failed_stopped" {
				t.Fatal(receipt.Reason)
			}
			if !restore {
				receipt.Steps = append(receipt.Steps, Step{"restore_previous", "succeeded"}, Step{"start_previous", "succeeded"}, Step{"health_previous", "succeeded"})
				if receipt.Validate(s, m) == nil {
					t.Fatal("stopped receipt accepted contradictory restoration steps")
				}
			}
		})
	}
}
