//go:build linux

package projectsystemd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func operationFixture(t *testing.T) (*os.Root, Identity, OperationRequest) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("private root journal requires root")
	}
	name := t.TempDir()
	if err := os.Chmod(name, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	s := fixtureSpec()
	req := OperationRequest{RequestID: "42345678-1234-1234-1234-123456789abc", RunID: "52345678-1234-1234-1234-123456789abc", StepID: "62345678-1234-1234-1234-123456789abc", PlanSHA256: strings.Repeat("a", 64), Operation: "install", Spec: &s}
	if _, err = InitOperations(context.Background(), root, s.Identity); err != nil {
		t.Fatal(err)
	}
	return root, s.Identity, req
}

func TestOperationJournalReplayAndConflict(t *testing.T) {
	root, id, req := operationFixture(t)
	ctx := context.Background()
	var calls atomic.Int32
	perform := func(_ context.Context, _ OperationRequest, r Receipt) (Snapshot, error) {
		calls.Add(1)
		return Snapshot{Name: r.Identity.ServiceName()}, nil
	}
	// Parallel identical calls must execute the side effect once.
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := executeRecorded(ctx, root, id, req, perform, nil); results <- err }()
	}
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate side effects", calls.Load())
	}
	for _, mutate := range []func(*OperationRequest){
		func(r *OperationRequest) { r.PlanSHA256 = strings.Repeat("b", 64) },
		func(r *OperationRequest) { r.RunID = "72345678-1234-1234-1234-123456789abc" },
		func(r *OperationRequest) { r.ExpectedRevision = 1 },
		func(r *OperationRequest) { r.RequestID = "82345678-1234-1234-1234-123456789abc" },
	} {
		changed := req
		mutate(&changed)
		if _, err := executeRecorded(ctx, root, id, changed, perform, nil); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	other := id
	other.ProjectID = "72345678-1234-1234-1234-123456789abc"
	if _, err := InitOperations(ctx, root, other); !errors.Is(err, ErrJournal) {
		t.Fatal("scope rebound", err)
	}
	view, err := InspectOperations(ctx, root, id)
	if err != nil || view.Revision != 1 || view.Records[0].State != "succeeded" || calls.Load() != 1 {
		t.Fatal(view, err, calls.Load())
	}
	// Reopen from a new handle; the record is not process-local deduplication.
	reopened, err := os.OpenRoot(root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err = executeRecorded(ctx, reopened, id, req, perform, nil); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestOperationJournalUnknownBlocksSuccessors(t *testing.T) {
	for _, stage := range []string{"intent", "effect", "failure"} {
		t.Run(stage, func(t *testing.T) {
			root, id, req := operationFixture(t)
			calls := 0
			perform := func(context.Context, OperationRequest, Receipt) (Snapshot, error) {
				calls++
				if stage == "failure" {
					return Snapshot{}, ErrBusy
				}
				return Snapshot{Name: id.ServiceName()}, nil
			}
			checkpoint := func(phase string) error {
				if phase == stage {
					return errors.New("injected interruption")
				}
				return nil
			}
			record, err := executeRecorded(context.Background(), root, id, req, perform, checkpoint)
			if !errors.Is(err, ErrUncertain) || record.State != "unknown" {
				t.Fatal(record, err)
			}
			want := 1
			if stage == "intent" {
				want = 0
			}
			if calls != want {
				t.Fatal(calls)
			}
			view, err := InspectOperations(context.Background(), root, id)
			if err != nil || view.Revision != 1 || view.Records[0].State != "unknown" {
				t.Fatal(view, err)
			}
			// Use the exact persisted request, including its definition snapshot.
			req = view.Records[0].Request
			if _, err = executeRecorded(context.Background(), root, id, req, perform, nil); !errors.Is(err, ErrUncertain) {
				t.Fatal(err)
			}
			req.RequestID = "82345678-1234-1234-1234-123456789abc"
			req.ExpectedRevision = 1
			if _, err = executeRecorded(context.Background(), root, id, req, perform, nil); !errors.Is(err, ErrUncertain) || calls != want {
				t.Fatal(err, calls)
			}
		})
	}
}

func TestOperationJournalRejectsCorruption(t *testing.T) {
	for _, kind := range []string{"mode", "symlink", "hardlink", "unknown-field", "duplicate-field", "revision", "scope", "pending-history"} {
		t.Run(kind, func(t *testing.T) {
			root, id, req := operationFixture(t)
			path := filepath.Join(root.Name(), journalName)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "mode":
				err = os.Chmod(path, 0644)
			case "symlink":
				err = os.Rename(path, path+".old")
				if err == nil {
					err = os.Symlink(path+".old", path)
				}
			case "hardlink":
				err = os.Link(path, path+".link")
			case "unknown-field":
				err = os.WriteFile(path, append([]byte("{\"extra\":true,"), raw[1:]...), 0600)
			case "duplicate-field":
				err = os.WriteFile(path, append([]byte("{\"version\":1,"), raw[1:]...), 0600)
			case "revision":
				err = os.WriteFile(path, []byte(strings.Replace(string(raw), `"revision":0`, `"revision":1`, 1)), 0600)
			case "scope":
				err = os.WriteFile(path, []byte(strings.Replace(string(raw), id.ProjectID, "72345678-1234-1234-1234-123456789abc", 1)), 0600)
			case "pending-history":
				receipt, _ := req.desired(id)
				j := operationJournal{Version: 1, OperationView: OperationView{Identity: id, Revision: 2, Records: []OperationRecord{{Request: req, State: "running", Receipt: receipt}, {Request: req, State: "running", Receipt: receipt}}}}
				raw, _ = json.Marshal(j)
				err = os.WriteFile(path, raw, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = InspectOperations(context.Background(), root, id); err == nil {
				t.Fatal("corrupt journal accepted", kind)
			}
			if _, err = ExecuteRecorded(context.Background(), root, id, req); err == nil {
				t.Fatal("corrupt journal dispatched", kind)
			}
		})
	}
}

func TestOperationJournalLimitsAndCancellation(t *testing.T) {
	root, id, req := operationFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ExecuteRecorded(ctx, root, id, req); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, operation := range []string{"enable", "shell", "", "install"} {
		bad := req
		bad.Operation = operation
		bad.Spec = nil
		if _, err := ExecuteRecorded(context.Background(), root, id, bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	// Seed a valid full history without performing 128 real service changes.
	j := operationJournal{Version: 1, OperationView: OperationView{Identity: id, Revision: maxOperations}}
	for i := 0; i < maxOperations; i++ {
		r := req
		r.RequestID = fmt.Sprintf("%08x-1234-1234-1234-123456789abc", i+1)
		r.ExpectedRevision = int64(i)
		receipt, _ := r.desired(id)
		j.Records = append(j.Records, OperationRecord{Request: r, Receipt: receipt, State: "succeeded", Snapshot: &Snapshot{Name: id.ServiceName()}})
	}
	dir, err := lockOperations(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	err = saveOperations(root, dir, j, false)
	dir.Close()
	if err != nil {
		t.Fatal(err)
	}
	req.ExpectedRevision = maxOperations
	if _, err = ExecuteRecorded(context.Background(), root, id, req); !errors.Is(err, ErrJournalFull) {
		t.Fatal(err)
	}
	if _, err = ExecuteRecorded(context.Background(), root, id, j.Records[0].Request); err != nil {
		t.Fatal("full history lost deduplication", err)
	}
}

func TestOperationJournalCompletionPersistenceFailure(t *testing.T) {
	root, id, req := operationFixture(t)
	calls := 0
	perform := func(context.Context, OperationRequest, Receipt) (Snapshot, error) {
		calls++
		// Inject a result too large to persist, after the side effect succeeded.
		return Snapshot{Name: id.ServiceName(), ControlGroup: strings.Repeat("x", maxJournalBytes)}, nil
	}
	record, err := executeRecorded(context.Background(), root, id, req, perform, nil)
	if !errors.Is(err, ErrUncertain) || !errors.Is(err, ErrJournalFull) || record.State != "unknown" {
		t.Fatal(record.State, err)
	}
	view, err := InspectOperations(context.Background(), root, id)
	if err != nil || view.Revision != 1 || view.Records[0].State != "unknown" {
		t.Fatal(view, err)
	}
	if _, err = executeRecorded(context.Background(), root, id, req, perform, nil); !errors.Is(err, ErrUncertain) || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestOperationJournalRequiresPrivateEmptyRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root")
	}
	for _, kind := range []string{"mode", "owner", "group", "nonempty"} {
		t.Run(kind, func(t *testing.T) {
			name := t.TempDir()
			if err := os.Chmod(name, 0700); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "mode":
				if err := os.Chmod(name, 0750); err != nil {
					t.Fatal(err)
				}
			case "owner":
				if err := os.Chown(name, 65534, 0); err != nil {
					t.Fatal(err)
				}
			case "group":
				if err := os.Chown(name, 0, 65534); err != nil {
					t.Fatal(err)
				}
			case "nonempty":
				if err := os.WriteFile(filepath.Join(name, "unrelated"), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.OpenRoot(name)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if _, err = InitOperations(context.Background(), root, fixtureSpec().Identity); err == nil {
				t.Fatal("unsafe root accepted", kind)
			}
			if _, err = os.Stat(filepath.Join(name, journalName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("initialization wrote a journal", err)
			}
		})
	}
}

type operationCrashFixture struct {
	Identity Identity
	Request  OperationRequest
	Phase    string
}

func TestRecordedSystemdCrashHelper(t *testing.T) {
	base := os.Getenv("NT_PDR_OPERATION_CRASH")
	if base == "" {
		t.Skip("subprocess only")
	}
	requireContainer(t)
	raw, err := os.ReadFile(filepath.Join(base, "fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f operationCrashFixture
	if err = json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(filepath.Join(base, "journal"))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	_, err = executeRecorded(context.Background(), root, f.Identity, f.Request, performOperation, func(phase string) error {
		if phase != f.Phase {
			return nil
		}
		if err := os.WriteFile(filepath.Join(base, "ready"), []byte(phase), 0600); err != nil {
			return err
		}
		time.Sleep(time.Hour)
		return nil
	})
	t.Fatal("crash helper unexpectedly returned", err)
}

func TestRecordedSystemdSurvivesKilledCaller(t *testing.T) {
	requireContainer(t)
	for _, phase := range []string{"intent", "effect"} {
		t.Run(phase, func(t *testing.T) {
			ctx := context.Background()
			s := fixtureSpec()
			s.Identity.Name = "recorded-" + phase
			s.Executable = "/opt/projectsystemd-linux.test"
			s.WorkingDirectory = "/opt"
			port := freePort(t)
			s.Arguments = appArgs(port, "recorded")
			receipt, err := Install(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { Stop(context.Background(), receipt) })
			base := t.TempDir()
			journal := filepath.Join(base, "journal")
			if err = os.Mkdir(journal, 0700); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(journal)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if _, err = InitOperations(ctx, root, s.Identity); err != nil {
				t.Fatal(err)
			}
			req := OperationRequest{RequestID: "92345678-1234-1234-1234-123456789abc", RunID: "52345678-1234-1234-1234-123456789abc", StepID: "62345678-1234-1234-1234-123456789abc", PlanSHA256: strings.Repeat("a", 64), Operation: "start", Previous: &receipt}
			raw, _ := json.Marshal(operationCrashFixture{s.Identity, req, phase})
			if err = os.WriteFile(filepath.Join(base, "fixture.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "-test.run=^TestRecordedSystemdCrashHelper$", "-test.timeout=30s")
			cmd.Env = append(os.Environ(), "NT_PDR_OPERATION_CRASH="+base)
			var output strings.Builder
			cmd.Stdout = &output
			cmd.Stderr = &output
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				if !waited {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err = os.Stat(filepath.Join(base, "ready")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					cmd.Process.Kill()
					cmd.Wait()
					waited = true
					t.Fatal("checkpoint timeout", output.String())
				}
				time.Sleep(20 * time.Millisecond)
			}
			short, cancel := context.WithTimeout(ctx, 75*time.Millisecond)
			_, err = InspectOperations(short, root, s.Identity)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("live writer did not hold lock", err)
			}
			if err = cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			cmd.Wait()
			waited = true
			view, err := InspectOperations(ctx, root, s.Identity)
			if err != nil || view.Revision != 1 || view.Records[0].State != "unknown" {
				t.Fatal(view, err)
			}
			before, err := Inspect(ctx, receipt)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "effect" {
				if before.ActiveState != "active" {
					t.Fatal(before)
				}
				healthyDirectory(t, port, "recorded", "/opt")
			} else if before.ActiveState != "inactive" {
				t.Fatal(before)
			}
			if _, err = ExecuteRecorded(ctx, root, s.Identity, req); !errors.Is(err, ErrUncertain) {
				t.Fatal(err)
			}
			req.RequestID = "a2345678-1234-1234-1234-123456789abc"
			req.ExpectedRevision = 1
			req.Operation = "stop"
			if _, err = ExecuteRecorded(ctx, root, s.Identity, req); !errors.Is(err, ErrUncertain) {
				t.Fatal(err)
			}
			after, err := Inspect(ctx, receipt)
			if err != nil || after.InvocationID != before.InvocationID || after.ActiveState != before.ActiveState {
				t.Fatal("unknown operation replayed", before, after, err)
			}
		})
	}
}

func TestRecordedSystemdAfterContainerRestart(t *testing.T) {
	requireContainer(t)
	if os.Getenv("NT_PDR_SYSTEMD_RESTART_CHECK") != "1" {
		t.Skip("requires restarted manager")
	}
	root, err := os.OpenRoot("/opt/nt-pdr-private-publication/operations")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	id := fixtureSpec().Identity
	id.Name = "published"
	id.UnitID = "32345678-1234-1234-1234-123456789abc"
	ctx := context.Background()
	view, err := InspectOperations(ctx, root, id)
	if err != nil || view.Revision != 11 {
		t.Fatal(view, err)
	}
	for _, record := range view.Records {
		if record.State != "succeeded" {
			t.Fatal(record)
		}
	}
	last := view.Records[len(view.Records)-1].Receipt
	before, err := Inspect(ctx, last)
	if err != nil {
		t.Fatal(err)
	}
	// Replaying the original v1 install must return historical evidence and must
	// not replace the current v2 definition or start this disabled service.
	again, err := ExecuteRecorded(ctx, root, id, view.Records[0].Request)
	if err != nil || again.Receipt != view.Records[0].Receipt {
		t.Fatal(again, err)
	}
	after, err := Inspect(ctx, last)
	if err != nil || after.ActiveState != before.ActiveState || after.InvocationID != before.InvocationID {
		t.Fatal(before, after, err)
	}
}
