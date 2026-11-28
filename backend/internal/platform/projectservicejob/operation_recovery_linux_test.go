//go:build linux

package projectservicejob

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"os"
	"os/exec"
	"puppeteer/backend/internal/platform/projectrunner"
	"syscall"
	"testing"
	"time"
)

func TestServiceOperationWireAndConfirmation(t *testing.T) {
	root, s, q, data := fixture(t)
	ctx := context.Background()
	guard := func(context.Context) error { return nil }
	source, e := execute(ctx, root, s, q, data, guard, &fakeDriver{})
	if e != nil {
		t.Fatal(e)
	}
	op := operationFixture(source, "restart", 0, 2)
	driver := &fakeOperationDriver{state: "active"}
	record, e := executeOperation(ctx, root, s, op, guard, driver)
	if e != nil {
		t.Fatal(e)
	}
	digest, _ := s.Digest()
	now := time.Now().UTC()
	m := OperationMessage{Type: OperationStatusStream, ConnectionEpoch: 7, QueryID: uuid.NewString(), ScopeSHA256: digest, Source: q, Request: op, IssuedAt: now, Deadline: now.Add(15 * time.Second)}
	if e = m.Fresh(s, now); e != nil {
		t.Fatal(e)
	}
	confirmed, e := confirmOperation(ctx, root, s, op, driver)
	if e != nil || confirmed.RequestSHA256 != record.RequestSHA256 || driver.starts != 1 || driver.stops != 1 {
		t.Fatal("confirmation repeated effects", e)
	}
	response := OperationResponse{QueryID: m.QueryID, ConnectionEpoch: 7, ObservedAt: time.Now().UTC(), Record: confirmed}
	if e = response.Validate(s, m); e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func(*OperationMessage){func(v *OperationMessage) { v.Request.SourceRunID = uuid.NewString() }, func(v *OperationMessage) { v.Request.SourceSHA256 = digest }, func(v *OperationMessage) { v.Request.Binding.PlanID = uuid.NewString() }, func(v *OperationMessage) { v.Source.Files.Binding.RunID = uuid.NewString() }, func(v *OperationMessage) { v.ConnectionEpoch = 0 }, func(v *OperationMessage) { v.Deadline = v.IssuedAt.Add(time.Minute) }, func(v *OperationMessage) { v.QueryID = "invalid" }} {
		changed := m
		mutate(&changed)
		if changed.Validate(s) == nil {
			t.Fatal("invalid operation message accepted")
		}
	}
	response.ConnectionEpoch++
	if response.Validate(s, m) == nil {
		t.Fatal("response from another connection accepted")
	}
	driver.state = "inactive"
	if _, e = confirmOperation(ctx, root, s, op, driver); !errors.Is(e, ErrConflict) {
		t.Fatal("changed runtime confirmed", e)
	}
	driver.state = "active"
	driver.badHealth = true
	if _, e = confirmOperation(ctx, root, s, op, driver); e == nil {
		t.Fatal("unhealthy successful restart confirmed")
	}
}

func TestServiceOperationCrashDoesNotRepeatEffects(t *testing.T) {
	root, s, q, data := fixture(t)
	ctx := context.Background()
	guard := func(context.Context) error { return nil }
	source, e := execute(ctx, root, s, q, data, guard, &fakeDriver{})
	if e != nil {
		t.Fatal(e)
	}
	op := operationFixture(source, "restart", 0, 2)
	op.Deadline = op.IssuedAt.Add(2 * time.Second)
	payload, _ := json.Marshal(struct {
		Scope   Scope
		Request OperationRequest
	}{s, op})
	if e = root.WriteFile("crash-fixture.json", payload, 0600); e != nil {
		t.Fatal(e)
	}
	executable, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	child := exec.Command(executable, "-test.run=^TestServiceOperationCrashChild$", "-test.v")
	child.Env = append(os.Environ(), "NT_OPERATION_CRASH_ROOT="+root.Name())
	output, e := child.CombinedOutput()
	if e == nil || child.ProcessState == nil {
		t.Fatal("child was not interrupted", e)
	}
	status, ok := child.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatal(string(output), e)
	}
	if raw, e := root.ReadFile("stop-effect"); e != nil || string(raw) != "stopped" {
		t.Fatal("effect marker missing", e)
	}
	view, e := Inspect(ctx, root, s)
	if e != nil || len(view.Operations) != 1 || view.Operations[0].State != projectrunner.Unknown {
		t.Fatal("crashed operation not fenced", e)
	}
	d := &fakeOperationDriver{state: "inactive"}
	if _, e = executeOperation(ctx, root, s, op, guard, d); !errors.Is(e, ErrUnknown) || d.stops != 0 || d.starts != 0 {
		t.Fatal("crashed operation replayed", e)
	}
	if _, e = confirmOperation(ctx, root, s, op, d); !errors.Is(e, ErrUnknown) {
		t.Fatal("incomplete journal confirmed", e)
	}
	if _, e = resolveInterruptedOperation(ctx, root, s, op, guard, d); !errors.Is(e, ErrConflict) {
		t.Fatal("unexpired attempt resolved", e)
	}
	time.Sleep(time.Until(op.Deadline) + 10*time.Millisecond)
	resolved, e := resolveInterruptedOperation(ctx, root, s, op, guard, d)
	if e != nil || resolved.State != projectrunner.Failed || resolved.Reason != "interrupted_verified" || resolved.ResolvedAt == nil || resolved.ResolutionHealth != "not_running" || d.starts != 0 || d.stops != 0 {
		t.Fatal("interruption resolution", e)
	}
	replay, e := resolveInterruptedOperation(ctx, root, s, op, guard, d)
	if e != nil || !replay.ResolvedAt.Equal(*resolved.ResolvedAt) {
		t.Fatal("resolution replay", e)
	}
	next := operationFixture(source, "start", 1, 3)
	if _, e = executeOperation(ctx, root, s, next, guard, d); e != nil || d.starts != 1 {
		t.Fatal("resolved operation still blocks", e)
	}

}
func TestServiceOperationCrashChild(t *testing.T) {
	path := os.Getenv("NT_OPERATION_CRASH_ROOT")
	if path == "" {
		t.Skip("crash subprocess only")
	}
	root, e := os.OpenRoot(path)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	raw, e := root.ReadFile("crash-fixture.json")
	if e != nil {
		t.Fatal(e)
	}
	var payload struct {
		Scope   Scope
		Request OperationRequest
	}
	if e = json.Unmarshal(raw, &payload); e != nil {
		t.Fatal(e)
	}
	d := &fakeOperationDriver{state: "active", afterStop: func() {
		f, e := root.OpenFile("stop-effect", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f.WriteString("stopped"); e != nil {
			t.Fatal(e)
		}
		if e = f.Sync(); e != nil {
			t.Fatal(e)
		}
		f.Close()
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}}
	_, e = executeOperation(context.Background(), root, payload.Scope, payload.Request, func(context.Context) error { return nil }, d)
	t.Fatal("did not reach interruption", e)
}

func TestServiceOperationNeverReceivedIsFenced(t *testing.T) {
	root, s, q, data := fixture(t)
	ctx := context.Background()
	guard := func(context.Context) error { return nil }
	source, e := execute(ctx, root, s, q, data, guard, &fakeDriver{})
	if e != nil {
		t.Fatal(e)
	}
	op := operationFixture(source, "restart", 0, 2)
	op.Deadline = op.IssuedAt.Add(time.Second)
	d := &fakeOperationDriver{state: "active"}
	if _, e = resolveInterruptedOperation(ctx, root, s, op, guard, d); !errors.Is(e, ErrConflict) {
		t.Fatal("unexpired missing request resolved", e)
	}
	time.Sleep(time.Until(op.Deadline) + 10*time.Millisecond)
	changed := op
	changed.SourceSHA256 = op.DefinitionSHA256
	if changed.Validate(s) != nil || changed.SourceSHA256 == source.RequestSHA256 {
		t.Fatal("invalid source mismatch fixture")
	}
	if _, e = resolveInterruptedOperation(ctx, root, s, changed, guard, d); e == nil {
		t.Fatal("unbound absent request accepted")
	}
	r, e := resolveInterruptedOperation(ctx, root, s, op, guard, d)
	if e != nil || !r.NotStarted || !r.StartedAt.IsZero() || len(r.Steps) != 0 || r.Reason != "not_received_verified" || d.starts != 0 || d.stops != 0 {
		t.Fatal("absent request fabricated execution", e)
	}
	view, e := Inspect(ctx, root, s)
	if e != nil || view.Epoch != 2 || view.OperationRevision != 1 {
		t.Fatal("absent request not fenced", e)
	}
	if _, e = executeOperation(ctx, root, s, op, guard, d); !errors.Is(e, projectrunner.ErrExpired) && !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("late original request accepted", e)
	}
	next := operationFixture(source, "stop", 1, 3)
	if _, e = executeOperation(ctx, root, s, next, guard, d); e != nil || d.stops != 1 {
		t.Fatal("new operation blocked", e)
	}
}
