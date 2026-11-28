//go:build linux

package application

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectfilejob"
)

// Two competing operator requests per revision exercise the API reservation,
// TLS agent channel and local journal through a disconnect and reconnect.
func TestProjectReleaseLinuxSoak(t *testing.T) {
	if os.Getenv("NT_PDR_SOAK") != "1" {
		t.Skip("set NT_PDR_SOAK=1 with a disposable test database")
	}
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "linux-soak")
	path := "/api/projects/" + f.Project + "/plans/" + f.Plan + "/file-runs"
	ctx := context.Background()
	root, err := os.OpenRoot(f.Directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	latencies := []time.Duration{}
	var rejects, restarts, cancellations int
	began := time.Now()
	for time.Since(began) < 2*time.Minute && len(latencies) < 100 {
		started := time.Now()
		simultaneous := make(chan struct{})
		results := make(chan result, 2)
		for range 2 {
			go func() {
				in := f.Input
				in.IdempotencyKey = uuid.NewString()
				<-simultaneous
				var response result
				defer func() { results <- response }()
				response = call(t, srv.URL, "POST", path, in, owner, origin)
			}()
		}
		close(simultaneous)
		var id string
		for range 2 {
			r := <-results
			switch r.status {
			case 200:
				if id != "" {
					t.Fatal("both admissions succeeded")
				}
				id = object(t, r)["id"].(string)
			case 409:
				rejects++
			default:
				t.Fatalf("admission HTTP %d %s", r.status, r.body)
			}
		}
		if id == "" {
			t.Fatal("both admissions rejected")
		}
		run := "/api/projects/" + f.Project + "/file-runs/" + id
		if cancellations == 0 && time.Since(began) > 30*time.Second {
			expect(t, call(t, srv.URL, "POST", run+"/cancel", map[string]any{}, owner, origin), 204)
			receipt := call(t, srv.URL, "GET", run, nil, owner, origin)
			expect(t, receipt, 200)
			if object(t, receipt)["state"] != "cancelled" {
				t.Fatal("queued cancellation did not complete")
			}
			cancellations++
			continue
		}
		if restarts == 0 && time.Since(began) > time.Minute {
			a.connectivity.DisconnectAgent(f.Agent.AgentID)
			for until := time.Now().Add(3 * time.Second); a.connectivity.AgentOnline(f.Agent.AgentID) && time.Now().Before(until); {
				time.Sleep(20 * time.Millisecond)
			}
			if _, err := a.connectivity.ResolveAgentFiles(ctx, f.Asset, f.Project, f.Unit); err == nil {
				t.Fatal("disconnected agent resolved")
			}
			startProbeAgent(t, f.Agent)
			restarts++
		}
		expect(t, call(t, srv.URL, "POST", run+"/start", map[string]any{}, owner, origin), 204)
		receipt := call(t, srv.URL, "GET", run, nil, owner, origin)
		expect(t, receipt, 200)
		rec := object(t, receipt)
		if rec["state"] != "succeeded" || rec["revision"] != float64(len(latencies)+1) {
			t.Fatal(rec)
		}
		latencies = append(latencies, time.Since(started))
		time.Sleep(1500 * time.Millisecond)
	}
	elapsed := time.Since(began)
	journal, err := projectfilejob.Inspect(ctx, root, projectfilejob.Owner{ProjectID: f.Project, UnitID: f.Unit, TargetID: f.Asset, RunnerID: f.Agent.AgentID})
	if err != nil {
		t.Fatal(err)
	}
	var locks int
	if err := a.db.Row(ctx, "SELECT count(*) FROM release_asset_reservations WHERE asset_id=$1", f.Asset).Scan(&locks); err != nil {
		t.Fatal(err)
	}
	var retired, retained int
	for _, record := range journal.Records {
		if record.Candidate == nil {
			t.Fatal("missing receipt")
		}
		_, statErr := root.Stat(filepath.Join("files", record.Candidate.Candidate()))
		if record.Retirement == "retired" && errors.Is(statErr, os.ErrNotExist) {
			retired++
			continue
		}
		if record.Retirement == "" && statErr == nil {
			retained++
			continue
		}
		t.Fatalf("journal and disk diverged for revision %d: retirement=%q err=%v", record.Activation.Revision, record.Retirement, statErr)
	}
	if cancellations != 1 || retained != 3 || retired != len(latencies)-3 {
		t.Fatalf("cancellations=%d retained=%d retired=%d", cancellations, retained, retired)
	}
	if elapsed < 2*time.Minute || restarts != 1 || len(latencies) < 10 || len(journal.Records) != len(latencies) || rejects != len(latencies)+cancellations || locks != 0 {
		t.Fatalf("elapsed=%s revisions=%d journal=%d conflicts=%d reconnects=%d reservations=%d", elapsed, len(latencies), len(journal.Records), rejects, restarts, locks)
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	t.Logf("elapsed=%s revisions=%d concurrent_conflicts=%d reconnects=%d reservations=%d cancellations=%d retained=%d retired=%d p50=%s p95=%s max=%s", elapsed, len(latencies), rejects, restarts, locks, cancellations, retained, retired, latencies[len(latencies)/2], latencies[(95*len(latencies)-1)/100], latencies[len(latencies)-1])
}
