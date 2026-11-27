//go:build windows

package projectwindowsjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
	"time"
)

func TestWindowsPreparationDurableReadyAndScopeReservation(t *testing.T) {
	s, q, data, _, _, d := prepareFixture(t)
	reserved, e := ReserveScope(context.Background(), s.Owner, s.Name, s.PublicationRoot, s.WrapperSHA256, s.Account)
	if e != nil || reserved.Validate() != nil || verifyReservedScope(context.Background(), reserved) != nil {
		t.Fatal(reserved, e)
	}
	if e = verifyReservedScope(context.Background(), s); !errors.Is(e, ErrConflict) {
		t.Fatal("arbitrary service SID accepted", e)
	}
	root, jobs := userStore(t, s)
	store := preparationDisk{jobs.tree, s}
	ctx := context.Background()
	lock, e := jobs.tree.Lock(ctx, "execution.lock")
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	ready, e := prepare(ctx, s, q, data, jobs, store, d, allow)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := jobs.tree.ReadFile(preparationName, maxJournalBytes)
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(raw, []byte("never-persist-this-value")) {
		t.Fatal("secret in durable preparation")
	}
	reopened, e := winprivate.OpenUserTree(root)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	durable := preparationDisk{reopened, s}
	p, e := durable.loadPreparation()
	if e != nil || preparationAllowsExecution(p, ready) != nil {
		t.Fatal(p, e)
	}
	count := len(d.calls)
	if _, e = prepare(ctx, s, q, data, diskStore{reopened, s}, durable, d, allow); e != nil || len(d.calls) != count+1 {
		t.Fatal("duplicate preparation effects", e, d.calls)
	}
	if winprivate.RequireLocalSystem() != nil {
		if _, e = Prepare(ctx, root, s, q, data, allow); !errors.Is(e, winprivate.ErrServiceIdentity) {
			t.Fatal("production machine gate", e)
		}
		for _, operation := range []func(context.Context, *os.Root, Scope, PreparationQuery, func(context.Context) error) (PreparationStatus, error){InspectPreparation, AbandonPreparation} {
			if _, e = operation(ctx, root, s, q.Query(), allow); !errors.Is(e, winprivate.ErrServiceIdentity) {
				t.Fatal("production recovery gate", e)
			}
		}
	}
	if e = jobs.tree.ReplaceFile(preparationName, append(raw, ' ')); e != nil {
		t.Fatal(e)
	}
	if _, e = durable.loadPreparation(); !errors.Is(e, ErrInvalid) {
		t.Fatal("noncanonical preparation accepted", e)
	}
}

func TestWindowsPreparationProcessDeathKeepsFence(t *testing.T) {
	type input struct {
		Scope   Scope
		Request PrepareRequest
		Data    []byte
		Version Request
	}
	if name := os.Getenv("NT_WINDOWS_PREPARATION_CHILD"); name != "" {
		root, e := os.OpenRoot(name)
		if e != nil {
			t.Fatal(e)
		}
		defer root.Close()
		tree, e := winprivate.OpenUserTree(root)
		if e != nil {
			t.Fatal(e)
		}
		defer tree.Close()
		lock, e := tree.Lock(context.Background(), "execution.lock")
		if e != nil {
			t.Fatal(e)
		}
		defer lock.Close()
		raw, e := tree.ReadFile("fixture.json", maxJournalBytes)
		if e != nil {
			t.Fatal(e)
		}
		var in input
		if e = json.Unmarshal(raw, &in); e != nil {
			t.Fatal(e)
		}
		d := &fakePreparation{s: in.Scope, q: in.Version, after: func(stage string) {
			if stage == "stage" {
				if e := tree.CreateAtomicFile("child-ready", []byte("staging")); e != nil {
					t.Fatal(e)
				}
				for {
					time.Sleep(time.Second)
				}
			}
		}}
		_, e = prepare(context.Background(), in.Scope, in.Request, in.Data, diskStore{tree, in.Scope}, preparationDisk{tree, in.Scope}, d, allow)
		t.Fatal("child returned", e)
	}
	s, q, data, _, _, d := prepareFixture(t)
	q.Files.Deadline = time.Now().UTC().Add(7 * time.Second)
	d.q.Files = q.Files
	root, jobs := userStore(t, s)
	raw, _ := json.Marshal(input{s, q, data, d.q})
	if e := jobs.tree.CreateAtomicFile("fixture.json", raw); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestWindowsPreparationProcessDeathKeepsFence$", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), "NT_WINDOWS_PREPARATION_CHILD="+root.Name())
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, e = jobs.tree.ReadFile("child-ready", 64); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not persist intent", e)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e = cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	_ = cmd.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	lock, e := jobs.tree.Lock(ctx, "execution.lock")
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	store := preparationDisk{jobs.tree, s}
	p, e := store.loadPreparation()
	if e != nil || p.State != "preparing" || p.Phase != "staging" {
		t.Fatal(p, e)
	}
	d.calls = nil
	if _, e = prepare(ctx, s, q, data, jobs, store, d, allow); !errors.Is(e, ErrUnknown) || len(d.calls) != 0 {
		t.Fatal("replayed killed preparation", e, d.calls)
	}
	if !errors.Is(preparationAllowsExecution(p, d.q), ErrUnknown) {
		t.Fatal("service switch bypassed incomplete preparation")
	}
	// The interrupted attempt can be canceled only after its original lease
	// expires. Retain the same OS lock across the observation and metadata change.
	if wait := time.Until(q.Files.Deadline) + 10*time.Millisecond; wait > 0 {
		time.Sleep(wait)
	}
	recovery, cancelRecovery := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelRecovery()
	status, e := abandonPreparation(recovery, s, q.Query(), jobs, store, allow)
	if e != nil || status.State != "abandoned" {
		t.Fatal(status, e)
	}
	reopened, e := winprivate.OpenUserTree(root)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	p, e = (preparationDisk{reopened, s}).loadPreparation()
	if e != nil || p.State != "abandoned" || p.AbandonedAt == nil {
		t.Fatal("abandonment did not survive reopening", p, e)
	}
	replacement, version := replacementPreparation(s, q)
	d.q = version
	ready, e := prepare(recovery, s, replacement, data, jobs, store, d, allow)
	if e != nil {
		t.Fatal(e)
	}
	result, e := apply(recovery, s, ready, jobs, &fakeDriver{}, allow)
	if e != nil || result.State != projectrunner.Succeeded {
		t.Fatal("replacement after interrupted preparation", result, e)
	}
}
