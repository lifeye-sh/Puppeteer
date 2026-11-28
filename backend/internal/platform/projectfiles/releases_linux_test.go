//go:build linux

package projectfiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var releaseOwner = ReleaseOwner{ProjectID: "12345678-1234-1234-1234-123456789abc", UnitID: "22345678-1234-1234-1234-123456789abc"}

func switchID(n int) string { return fmt.Sprintf("%08x-0000-0000-0000-123456789abc", n) }
func releaseFixture(t *testing.T) (*os.Root, string, Receipt, Receipt) {
	t.Helper()
	root, name := stagingRoot(t)
	var candidates []Receipt
	for i := 1; i <= 2; i++ {
		data := zipFiles(t, []string{"index.html"}, 0600, fmt.Sprintf("v%d", i))
		in := inputFor(data)
		in.AttemptID = switchID(100 + i)
		r, err := Stage(context.Background(), root, in, data)
		if err != nil {
			t.Fatal(err)
		}
		candidates = append(candidates, r)
	}
	if _, err := InitRelease(context.Background(), root, releaseOwner); err != nil {
		t.Fatal(err)
	}
	return root, name, candidates[0], candidates[1]
}
func activateRequest(n int, revision int64, candidate Receipt) SwitchRequest {
	return SwitchRequest{RequestID: switchID(n), Owner: releaseOwner, ExpectedRevision: revision, Action: "activate", Candidate: &candidate}
}

func TestFileReleaseActivateRollbackAndPinnedReaders(t *testing.T) {
	root, _, v1, v2 := releaseFixture(t)
	ctx := context.Background()
	if _, _, err := OpenCurrent(ctx, root, releaseOwner); !errors.Is(err, ErrNoActiveRelease) {
		t.Fatal(err)
	}
	first := activateRequest(1, 0, v1)
	result, err := SwitchRelease(ctx, root, first)
	if err != nil || result.Revision != 1 || result.Status != "applied" {
		t.Fatal(result, err)
	}
	pinned, _, err := OpenCurrent(ctx, root, releaseOwner)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _, e := OpenCurrent(r.Context(), root, releaseOwner)
		if e != nil {
			http.Error(w, "not ready", 503)
			return
		}
		defer payload.Close()
		b, e := payload.ReadFile("index.html")
		if e != nil {
			http.Error(w, "missing", 500)
			return
		}
		w.Write(b)
	}))
	defer server.Close()
	read := func() string {
		t.Helper()
		resp, e := http.Get(server.URL)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		b, e := io.ReadAll(resp.Body)
		if e != nil || resp.StatusCode != 200 {
			t.Fatal(string(b), e)
		}
		return string(b)
	}
	if read() != "v1" {
		t.Fatal("wrong initial files")
	}
	second := activateRequest(2, 1, v2)
	if _, err = SwitchRelease(ctx, root, second); err != nil {
		t.Fatal(err)
	}
	if read() != "v2" {
		t.Fatal("new consumer did not switch")
	}
	if b, e := pinned.ReadFile("index.html"); e != nil || string(b) != "v1" {
		t.Fatal("pinned reader changed", e)
	}
	// A retry returns its historical result, not the latest active version.
	result, err = SwitchRelease(ctx, root, first)
	if err != nil || !result.Replayed || result.Revision != 1 || !sameReceipt(result.Current, &v1) {
		t.Fatal(result, err)
	}
	view, err := InspectRelease(ctx, root, releaseOwner)
	if err != nil || view.Revision != 2 || !sameReceipt(view.Current, &v2) {
		t.Fatal(view, err)
	}
	rollback := SwitchRequest{RequestID: switchID(3), Owner: releaseOwner, ExpectedRevision: 2, Action: "rollback"}
	result, err = SwitchRelease(ctx, root, rollback)
	if err != nil || result.Revision != 3 || !sameReceipt(result.Previous, &v2) {
		t.Fatal(result, err)
	}
	if read() != "v1" {
		t.Fatal("rollback did not restore v1")
	}
	if _, e := Verify(ctx, root, v2); e != nil {
		t.Fatal("rollback removed v2", e)
	}
}

func TestFileReleaseScopeConflictsAndIntegrity(t *testing.T) {
	root, _, v1, v2 := releaseFixture(t)
	ctx := context.Background()
	other := releaseOwner
	other.ProjectID = switchID(99)
	if _, e := InitRelease(ctx, root, other); !errors.Is(e, ErrReleaseOwner) {
		t.Fatal(e)
	}
	if _, e := InspectRelease(ctx, root, other); !errors.Is(e, ErrReleaseOwner) {
		t.Fatal(e)
	}
	wrong := activateRequest(1, 0, v1)
	wrong.Owner = other
	if _, e := SwitchRelease(ctx, root, wrong); !errors.Is(e, ErrReleaseOwner) {
		t.Fatal(e)
	}
	first := activateRequest(1, 0, v1)
	if _, e := SwitchRelease(ctx, root, first); e != nil {
		t.Fatal(e)
	}
	changed := first
	changed.Candidate = &v2
	if _, e := SwitchRelease(ctx, root, changed); !errors.Is(e, ErrConflict) {
		t.Fatal("id reused", e)
	}
	if _, e := SwitchRelease(ctx, root, activateRequest(2, 0, v2)); !errors.Is(e, ErrConflict) {
		t.Fatal("stale revision accepted", e)
	}
	if e := root.WriteFile(v2.Candidate()+"/payload/index.html", []byte("xx"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := SwitchRelease(ctx, root, activateRequest(2, 1, v2)); !errors.Is(e, ErrIntegrity) {
		t.Fatal("tampered candidate selected", e)
	}
	v, e := InspectRelease(ctx, root, releaseOwner)
	if e != nil || v.Revision != 1 || v.PendingRequestID != "" || !sameReceipt(v.Current, &v1) {
		t.Fatal(v, e)
	}
	// An unrelated pre-existing intent is never overwritten or silently removed.
	if e = root.WriteFile(intentName, []byte(`{}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = InspectRelease(ctx, root, releaseOwner); !errors.Is(e, ErrIntegrity) {
		t.Fatal("corrupt intent ignored", e)
	}
}

func TestFileReleaseConcurrentRevisionAndPersistentReplay(t *testing.T) {
	root, name, v1, v2 := releaseFixture(t)
	ctx := context.Background()
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i, r := range []Receipt{v1, v2} {
		wg.Add(1)
		go func(i int, r Receipt) {
			defer wg.Done()
			<-start
			_, e := SwitchRelease(ctx, root, activateRequest(i+1, 0, r))
			results <- e
		}(i, r)
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for e := range results {
		if e == nil {
			success++
		} else if errors.Is(e, ErrConflict) {
			conflict++
		} else {
			t.Fatal(e)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal(success, conflict)
	}
	other, e := os.OpenRoot(name)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	v, e := InspectRelease(ctx, other, releaseOwner)
	if e != nil || v.Revision != 1 {
		t.Fatal(v, e)
	}
	winning := 1
	if sameReceipt(v.Current, &v2) {
		winning = 2
	}
	r, e := SwitchRelease(ctx, other, activateRequest(winning, 0, *v.Current))
	if e != nil || !r.Replayed || r.Revision != 1 {
		t.Fatal(r, e)
	}
}

func TestFileReleaseExplicitReconciliationAndCancellation(t *testing.T) {
	for _, point := range []string{"intent_synced", "state_renamed", "state_synced"} {
		t.Run(point, func(t *testing.T) {
			root, _, v1, v2 := releaseFixture(t)
			ctx := context.Background()
			if _, e := SwitchRelease(ctx, root, activateRequest(1, 0, v1)); e != nil {
				t.Fatal(e)
			}
			req := activateRequest(2, 1, v2)
			cancelled, cancel := context.WithCancel(ctx)
			_, e := switchRelease(cancelled, root, req, func(at string) error {
				if at == point {
					cancel()
				}
				return nil
			})
			cancel()
			if !errors.Is(e, ErrUncertain) {
				t.Fatal("uncertain outcome lost", e)
			}
			v, e := InspectRelease(ctx, root, releaseOwner)
			if e != nil || v.PendingRequestID != req.RequestID {
				t.Fatal(v, e)
			}
			if _, e = SwitchRelease(ctx, root, req); !errors.Is(e, ErrReleasePending) {
				t.Fatal("automatic retry", e)
			}
			if _, _, e = OpenCurrent(ctx, root, releaseOwner); !errors.Is(e, ErrReleasePending) {
				t.Fatal("consumer ignored unresolved transition", e)
			}
			if _, e = ReconcileRelease(ctx, root, releaseOwner, switchID(99)); !errors.Is(e, ErrConflict) {
				t.Fatal(e)
			}
			r, e := ReconcileRelease(ctx, root, releaseOwner, req.RequestID)
			if e != nil || !r.Reconciled || r.Revision != 2 {
				t.Fatal(r, e)
			}
			want := "applied"
			current := v2
			if point == "intent_synced" {
				want = "not_applied"
				current = v1
			}
			if r.Status != want || !sameReceipt(r.Current, &current) {
				t.Fatal(r)
			}
			r, e = SwitchRelease(ctx, root, req)
			if e != nil || !r.Replayed || r.Status != want {
				t.Fatal(r, e)
			}
			r, e = ReconcileRelease(ctx, root, releaseOwner, req.RequestID)
			if e != nil || r.Status != want {
				t.Fatal("repeat reconcile", r, e)
			}
			v, e = InspectRelease(ctx, root, releaseOwner)
			if e != nil || v.PendingRequestID != "" || v.Revision != 2 {
				t.Fatal(v, e)
			}
		})
	}
}

func TestFileReleaseMetadataAndCapacity(t *testing.T) {
	root, _, v1, v2 := releaseFixture(t)
	ctx := context.Background()
	for i := 0; i < MaxReleaseTransitions; i++ {
		candidate := v1
		if i%2 != 0 {
			candidate = v2
		}
		if _, e := SwitchRelease(ctx, root, activateRequest(i+1, int64(i), candidate)); e != nil {
			t.Fatal(i, e)
		}
	}
	if _, e := SwitchRelease(ctx, root, activateRequest(1000, MaxReleaseTransitions, v1)); !errors.Is(e, ErrReleaseCapacity) {
		t.Fatal(e)
	}
	if r, e := SwitchRelease(ctx, root, activateRequest(1, 0, v1)); e != nil || !r.Replayed {
		t.Fatal(r, e)
	}
	raw, e := root.ReadFile(stateName)
	if e != nil {
		t.Fatal(e)
	}
	for _, bad := range [][]byte{append([]byte(" "), raw...), bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":1,"version":1`), 1), bytes.Replace(raw, []byte(`"version":1`), []byte(`"Version":1`), 1)} {
		if e = root.WriteFile(stateName, bad, 0600); e != nil {
			t.Fatal(e)
		}
		if _, e = InspectRelease(ctx, root, releaseOwner); !errors.Is(e, ErrIntegrity) {
			t.Fatal("non-canonical metadata accepted", e)
		}
	}
}

// A separate real process holds flock and is killed at a durable boundary.
func TestFileReleaseProcessHelper(t *testing.T) {
	if os.Getenv("NT_PDR_RELEASE_HELPER") != "1" {
		t.Skip("subprocess helper")
	}
	root, e := os.OpenRoot(os.Getenv("NT_PDR_RELEASE_ROOT"))
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	var req SwitchRequest
	if e = json.Unmarshal([]byte(os.Getenv("NT_PDR_RELEASE_REQUEST")), &req); e != nil {
		t.Fatal(e)
	}
	_, e = switchRelease(context.Background(), root, req, func(point string) error {
		if point == os.Getenv("NT_PDR_RELEASE_POINT") {
			if err := root.WriteFile("checkpoint", []byte(point), 0600); err != nil {
				return err
			}
			select {} // Parent sends SIGKILL; no deferred cleanup executes.
		}
		return nil
	})
	t.Fatal("helper unexpectedly returned", e)
}
func TestFileReleaseSurvivesKilledWriter(t *testing.T) {
	for _, point := range []string{"intent_synced", "state_renamed", "state_synced"} {
		t.Run(point, func(t *testing.T) {
			root, name, v1, v2 := releaseFixture(t)
			ctx := context.Background()
			if _, e := SwitchRelease(ctx, root, activateRequest(1, 0, v1)); e != nil {
				t.Fatal(e)
			}
			req := activateRequest(2, 1, v2)
			raw, _ := json.Marshal(req)
			binary, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			cmd := exec.Command(binary, "-test.run=^TestFileReleaseProcessHelper$", "-test.timeout=20s")
			cmd.Env = append(os.Environ(), "NT_PDR_RELEASE_HELPER=1", "NT_PDR_RELEASE_ROOT="+name, "NT_PDR_RELEASE_REQUEST="+string(raw), "NT_PDR_RELEASE_POINT="+point)
			var output bytes.Buffer
			cmd.Stdout = &output
			cmd.Stderr = &output
			if e = cmd.Start(); e != nil {
				t.Fatal(e)
			}
			defer func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, e = os.Stat(filepath.Join(name, "checkpoint")); e == nil {
					break
				}
				if !errors.Is(e, fs.ErrNotExist) || time.Now().After(deadline) {
					cmd.Process.Kill()
					cmd.Wait()
					t.Fatal("checkpoint missing", e, output.String())
				}
				time.Sleep(10 * time.Millisecond)
			}
			waiting, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			_, e = InspectRelease(waiting, root, releaseOwner)
			cancel()
			if !errors.Is(e, context.DeadlineExceeded) {
				t.Fatal("cross-process lock missing", e)
			}
			if e = cmd.Process.Kill(); e != nil {
				t.Fatal(e)
			}
			if e = cmd.Wait(); e == nil {
				t.Fatal("child not killed")
			}
			v, e := InspectRelease(ctx, root, releaseOwner)
			if e != nil || v.PendingRequestID != req.RequestID {
				t.Fatal(v, e)
			}
			r, e := ReconcileRelease(ctx, root, releaseOwner, req.RequestID)
			if e != nil {
				t.Fatal(r, e)
			}
			want := "applied"
			if point == "intent_synced" {
				want = "not_applied"
			}
			if r.Status != want || r.Revision != 2 {
				t.Fatal(r)
			}
			if _, e = Verify(ctx, root, v1); e != nil {
				t.Fatal(e)
			}
			if _, e = Verify(ctx, root, v2); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestFileReleaseIntentMismatchBlocksRecovery(t *testing.T) {
	root, _, v1, _ := releaseFixture(t)
	ctx := context.Background()
	req := activateRequest(1, 0, v1)
	_, e := switchRelease(ctx, root, req, func(string) error { return errors.New("injected interruption") })
	if !errors.Is(e, ErrUncertain) {
		t.Fatal(e)
	}
	var intent releaseIntent
	if e = readReleaseJSON(root, intentName, &intent); e != nil {
		t.Fatal(e)
	}
	intent.AppliedSHA256 = strings.Repeat("0", 64)
	raw, _ := json.Marshal(intent)
	if e = root.WriteFile(intentName, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = ReconcileRelease(ctx, root, releaseOwner, req.RequestID); !errors.Is(e, ErrIntegrity) {
		t.Fatal("guessed through mismatching intent", e)
	}
	if _, e = root.Stat(intentName); e != nil {
		t.Fatal("corrupt intent removed", e)
	}
}

func TestFileReleaseRecoversInterruptedAbort(t *testing.T) {
	root, _, v1, _ := releaseFixture(t)
	ctx := context.Background()
	req := activateRequest(1, 0, v1)
	_, err := switchRelease(ctx, root, req, func(string) error { return errors.New("interrupted before selection") })
	if !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	// Model recovery interrupted after recording not_applied, before removing
	// the intent. A later recovery must preserve that decision and revision.
	dir, err := lockRelease(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	s, _, _, err := loadRelease(root, releaseOwner)
	if err == nil {
		err = writeReleaseJSON(root, dir, stateName, s.append(req, "not_applied"), false, nil)
	}
	dir.Close()
	if err != nil {
		t.Fatal(err)
	}
	r, err := ReconcileRelease(ctx, root, releaseOwner, req.RequestID)
	if err != nil || r.Status != "not_applied" || r.Revision != 1 || r.Current != nil {
		t.Fatal(r, err)
	}
	r, err = SwitchRelease(ctx, root, req)
	if err != nil || !r.Replayed || r.Status != "not_applied" || r.Revision != 1 {
		t.Fatal(r, err)
	}
	// An explicit new request can activate after the aborted revision.
	if r, err = SwitchRelease(ctx, root, activateRequest(2, 1, v1)); err != nil || r.Revision != 2 || !sameReceipt(r.Current, &v1) {
		t.Fatal(r, err)
	}
}

func TestFileReleaseConcurrentIdenticalRequests(t *testing.T) {
	root, _, v1, _ := releaseFixture(t)
	req := activateRequest(1, 0, v1)
	start := make(chan struct{})
	type outcome struct {
		result SwitchResult
		err    error
	}
	results := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			r, err := SwitchRelease(context.Background(), root, req)
			results <- outcome{r, err}
		}()
	}
	close(start)
	replayed := 0
	for i := 0; i < 2; i++ {
		out := <-results
		if out.err != nil || out.result.Revision != 1 || out.result.Status != "applied" {
			t.Fatal(out)
		}
		if out.result.Replayed {
			replayed++
		}
	}
	if replayed != 1 {
		t.Fatal("expected exactly one replay", replayed)
	}
}
