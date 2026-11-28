package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"sort"
	"sync"
	"testing"
	"time"
)

type expiryFixture struct {
	pool           *pgxpool.Pool
	app            *App
	actor, project string
	runs           []projectrelease.ProbeRun
}

func newExpiryFixture(t *testing.T, count int) expiryFixture {
	t.Helper()
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "expiry-fixture")
	assets := []string{f.Asset}
	cred := postID(t, srv, "/api/admin/credentials", credInput("expiry candidates"), owner)
	for i := 1; i < count; i++ {
		asset := postID(t, srv, "/api/admin/assets", assetInput(fmt.Sprintf("expiry-%d", i), cred, ""), owner)
		postID(t, srv, "/api/projects/"+f.Project+"/units/"+f.Unit+"/targets", map[string]any{"assetId": asset, "version": f.Input.UnitVersion}, owner)
		f.Input.UnitVersion++
		assets = append(assets, asset)
	}
	response := call(t, srv.URL, "POST", "/api/projects/"+f.Project+"/plans", f.Input, owner, origin)
	expect(t, response, 200)
	plan := object(t, response)
	out := expiryFixture{pool: pool, app: a, project: f.Project}
	if e := pool.QueryRow(context.Background(), `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&out.actor); e != nil {
		t.Fatal(e)
	}
	for _, asset := range assets {
		run, e := a.projectProbeStore().Enqueue(context.Background(), out.actor, f.Project, plan["id"].(string), projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: asset}, probeAuthorization(a))
		if e != nil {
			t.Fatal(e)
		}
		out.runs = append(out.runs, run)
	}
	sort.Slice(out.runs, func(i, j int) bool { return out.runs[i].ID < out.runs[j].ID })
	return out
}
func (f expiryFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, e := f.pool.Exec(context.Background(), sql, args...); e != nil {
		t.Fatal(e)
	}
}
func (f expiryFixture) state(t *testing.T, id string) string {
	t.Helper()
	var state string
	if e := f.pool.QueryRow(context.Background(), `SELECT state FROM release_probe_steps WHERE run_id=$1`, id).Scan(&state); e != nil {
		t.Fatal(e)
	}
	return state
}
func (f expiryFixture) pastQueue(t *testing.T) {
	f.exec(t, `UPDATE release_probe_runs SET created_at=clock_timestamp()-interval '20 minutes',queue_until=clock_timestamp()-interval '10 minutes'`)
}
func (f expiryFixture) pastDispatch(t *testing.T, d projectrelease.ProbeDispatch) {
	t.Helper()
	q := d.Request
	q.IssuedAt = q.IssuedAt.Add(-2 * time.Minute)
	q.Deadline = q.Deadline.Add(-2 * time.Minute)
	digest, _ := q.Digest()
	raw, _ := json.Marshal(q)
	f.exec(t, `UPDATE release_probe_steps SET request=$2,request_sha256=$3,started_at=$4,deadline=$5 WHERE run_id=$1`, q.Binding.RunID, raw, digest, q.IssuedAt, q.Deadline)
}

func TestProjectProbeMaintenancePagesAndPoison(t *testing.T) {
	f := newExpiryFixture(t, probeExpiryPageSize+8)
	ctx := context.Background()
	s := f.app.projectProbeStore()
	cap := probeCapability()
	dispatch := map[int]projectrelease.ProbeDispatch{}
	for _, i := range []int{0, 1, 2, 3, 5} {
		d, e := s.Begin(ctx, f.actor, f.project, f.runs[i].ID, cap, probeAuthorization(f.app))
		if e != nil {
			t.Fatal(e)
		}
		dispatch[i] = d
	}
	if e := s.Complete(ctx, f.project, f.runs[2].ID, dispatch[2].ClaimToken, probeReceipt(t, dispatch[2]), cap, probeAuthorization(f.app)); e != nil {
		t.Fatal(e)
	}
	if e := s.Interrupt(ctx, f.project, f.runs[3].ID, dispatch[3].ClaimToken); e != nil {
		t.Fatal(e)
	}
	f.pastQueue(t)
	f.exec(t, `UPDATE release_probe_runs SET queue_until=clock_timestamp()+interval '10 minutes' WHERE id=$1`, f.runs[4].ID)
	f.pastDispatch(t, dispatch[0])
	f.pastDispatch(t, dispatch[1])
	f.exec(t, `UPDATE release_probe_steps SET request_sha256=repeat('0',64) WHERE run_id=$1`, f.runs[0].ID)
	for _, limit := range []int{0, 101} {
		if _, e := s.ExpiredProbeRuns(ctx, projectrelease.ProbeExpiryCursor{}, limit); !errors.Is(e, fault.Invalid) {
			t.Fatal("unbounded page", e)
		}
	}
	if _, e := s.ExpiredProbeRuns(ctx, projectrelease.ProbeExpiryCursor{ProjectID: f.project}, 10); !errors.Is(e, fault.Invalid) {
		t.Fatal("partial cursor", e)
	}
	first, e := f.app.expireProjectProbes(ctx, projectrelease.ProbeExpiryCursor{})
	if e != nil || first.Examined != 25 || first.Changed != 24 || first.Failed != 1 || first.Next.RunID == "" {
		t.Fatal("first bounded page", first, e)
	}
	second, e := f.app.expireProjectProbes(ctx, first.Next)
	if e != nil || second.Examined != 4 || second.Changed != 4 || second.Next.RunID != "" {
		t.Fatal("later page starved", second, e)
	}
	for i, want := range map[int]string{0: "running", 1: "unknown", 2: "succeeded", 3: "unknown", 4: "queued", 5: "running"} {
		if got := f.state(t, f.runs[i].ID); got != want {
			t.Fatal(i, got, want)
		}
	}
	for _, i := range []int{1, 3} {
		if _, e := s.Enqueue(ctx, f.actor, f.project, f.runs[i].PlanID, projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: f.runs[i].SnapshotSHA256, AssetID: f.runs[i].AssetID}, probeAuthorization(f.app)); !errors.Is(e, fault.Conflict) {
			t.Fatal("unknown reservation released", e)
		}
	}
	// Fix the fixture corruption. A wrapped pass revisits it without replaying.
	f.pastDispatch(t, dispatch[0])
	last, e := f.app.expireProjectProbes(ctx, second.Next)
	if e != nil || last.Changed != 1 || last.Failed != 0 {
		t.Fatal("poison not revisited", last, e)
	}
	repeat, e := f.app.expireProjectProbes(ctx, last.Next)
	if e != nil || repeat.Examined != 0 {
		t.Fatal("terminal records scanned", repeat, e)
	}
}

func TestProjectProbeMaintenanceLocksAndAudit(t *testing.T) {
	f := newExpiryFixture(t, 3)
	ctx := context.Background()
	s := f.app.projectProbeStore()
	f.pastQueue(t)
	// Cleanup must still work after the actor and asset lose access or the
	// project is archived. This system operation cannot dispatch remote work.
	f.exec(t, `UPDATE release_projects SET archived=true WHERE id=$1`, f.project)
	f.exec(t, `UPDATE users SET status='disabled' WHERE id=$1`, f.actor)
	f.exec(t, `UPDATE resource_registry SET enabled=false WHERE kind='asset'`)
	lock, e := f.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Rollback(ctx)
	if _, e = lock.Exec(ctx, `SELECT id FROM release_projects WHERE id=$1 FOR UPDATE`, f.project); e != nil {
		t.Fatal(e)
	}
	c, cancel := context.WithTimeout(ctx, time.Second)
	changed, skipped, e := s.ExpireAvailable(c, f.project, f.runs[0].ID)
	cancel()
	if e != nil || changed || !skipped {
		t.Fatal("project lock blocked", changed, skipped, e)
	}
	lock.Rollback(ctx)
	lock, e = f.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Rollback(ctx)
	if _, e = lock.Exec(ctx, `SELECT id FROM release_probe_steps WHERE run_id=$1 FOR UPDATE`, f.runs[0].ID); e != nil {
		t.Fatal(e)
	}
	page, e := f.app.expireProjectProbes(ctx, projectrelease.ProbeExpiryCursor{})
	if e != nil || page.Skipped != 1 || page.Changed != 2 {
		t.Fatal("step lock blocked later rows", page, e)
	}
	lock.Rollback(ctx)
	f.exec(t, `CREATE FUNCTION reject_expiry_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.probes.cancelled' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_expiry_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_expiry_audit();`)
	page, e = f.app.expireProjectProbes(ctx, projectrelease.ProbeExpiryCursor{})
	if e != nil || page.Failed != 1 || page.Changed != 0 || f.state(t, f.runs[0].ID) != "queued" {
		t.Fatal("failed audit mutated state", page, e)
	}
	var events int
	if e = f.pool.QueryRow(ctx, `SELECT count(*) FROM release_probe_events WHERE run_id=$1`, f.runs[0].ID).Scan(&events); e != nil || events != 1 {
		t.Fatal("failed audit left event", events, e)
	}
	f.exec(t, `DROP TRIGGER reject_expiry_audit ON operation_logs`)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, e := s.ExpireAvailable(ctx, f.project, f.runs[0].ID); results <- e }()
	}
	wg.Wait()
	close(results)
	for e := range results {
		if e != nil {
			t.Fatal(e)
		}
	}
	if e = f.pool.QueryRow(ctx, `SELECT count(*) FROM release_probe_events WHERE run_id=$1`, f.runs[0].ID).Scan(&events); e != nil || events != 2 {
		t.Fatal("concurrent expiry duplicated event", events, e)
	}
}

func TestProjectProbeMaintenanceLifecycle(t *testing.T) {
	f := newExpiryFixture(t, 2)
	ctx := context.Background()
	f.pastQueue(t)
	// A blocked audit proves supervised maintenance waits for transaction exit.
	block, e := f.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer block.Rollback(ctx)
	if _, e = block.Exec(ctx, `LOCK TABLE operation_logs IN SHARE MODE`); e != nil {
		t.Fatal(e)
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	f.app.StartBackgroundServices(life)
	t.Cleanup(func() {
		cancel()
		c, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		if e := f.app.pauseBackground(c); e != nil {
			t.Error(e)
		}
	})
	// Wait for the scanner's transaction, not a fixed sleep or a synthetic timer.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting bool
		if e = f.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks l JOIN pg_stat_activity a ON a.pid=l.pid WHERE l.relation='operation_logs'::regclass AND NOT l.granted AND a.query LIKE 'INSERT INTO operation_logs%' AND EXISTS(SELECT 1 FROM pg_locks held WHERE held.pid=l.pid AND held.relation='release_probe_steps'::regclass AND held.granted))`).Scan(&waiting); e != nil {
			t.Fatal(e)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("maintenance did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	pause, done := context.WithTimeout(ctx, 3*time.Second)
	e = f.app.pauseBackground(pause)
	done()
	if e != nil {
		t.Fatal("supervisor did not stop", e)
	}
	block.Rollback(ctx)
	for _, r := range f.runs {
		if f.state(t, r.ID) != "queued" {
			t.Fatal("cancelled transaction committed")
		}
	}
	f.app.resumeBackground()
	deadline = time.Now().Add(5 * time.Second)
	for f.state(t, f.runs[0].ID) != "cancelled" || f.state(t, f.runs[1].ID) != "cancelled" {
		if time.Now().After(deadline) {
			t.Fatal("resume did not catch up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A newly due record is handled by the next periodic pass, without another
	// startup/resume call. Its queued reservation was released by cancellation.
	old := f.runs[0]
	run, e := f.app.projectProbeStore().Enqueue(ctx, f.actor, f.project, old.PlanID, projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: old.SnapshotSHA256, AssetID: old.AssetID}, probeAuthorization(f.app))
	if e != nil {
		t.Fatal(e)
	}
	f.pastQueue(t)
	deadline = time.Now().Add(8 * time.Second)
	for f.state(t, run.ID) != "cancelled" {
		if time.Now().After(deadline) {
			t.Fatal("periodic expiry did not run")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
