package application

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

func probeAuthorization(a *App) projectrelease.ProbeAuthorize {
	return func(ctx context.Context, actor, asset string) error {
		subject, err := a.identity.Subject(ctx, actor)
		if err != nil {
			return err
		}
		if !subject.Enabled {
			return fault.Denied
		}
		if err = a.allowed(ctx, &subject.User, "project.manage"); err != nil {
			return err
		}
		_, err = a.projectTargetAsset(ctx, &subject.User, asset, "127.0.0.1")
		return err
	}
}
func probeCapability() projectrunner.Capability {
	return projectrunner.Capability{Protocol: projectrunner.Protocol, RunnerID: uuid.NewString(), Platform: projectrunner.Platform{OS: "linux", Architecture: "amd64"}, Operations: []string{projectrunner.ProbeHost}}
}
func probeReceipt(t *testing.T, d projectrelease.ProbeDispatch) []byte {
	t.Helper()
	digest, err := d.Request.Digest()
	if err != nil {
		t.Fatal(err)
	}
	r := projectrunner.Receipt{Binding: d.Request.Binding, RequestSHA256: digest, State: projectrunner.Succeeded, StartedAt: d.Request.IssuedAt, FinishedAt: d.Request.IssuedAt, Evidence: &projectrunner.ProbeEvidence{Platform: d.Request.Platform, ServiceManager: "unavailable"}}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestProjectProbeRunsRealMemberAndAssetRevocation(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "probe-member-scope")
	base := "/api/projects/" + f.Project
	response := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, response, 200)
	plan := object(t, response)
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "probe members", "permissions": []string{"project.manage"}}, owner)
	ids := map[string]string{}
	for _, name := range []string{"probe-editor", "probe-viewer", "probe-outsider"} {
		ids[name] = postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	addProjectMember(t, srv, owner, f.Project, "probe-editor", "maintainer")
	addProjectMember(t, srv, owner, f.Project, "probe-viewer", "viewer")
	s := a.projectProbeStore()
	auth := probeAuthorization(a)
	cap := probeCapability()
	editor := ids["probe-editor"]
	viewer := ids["probe-viewer"]
	in := projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}
	planID := plan["id"].(string)
	if _, e := s.Enqueue(ctx, viewer, f.Project, planID, in, auth); !errors.Is(e, fault.Denied) {
		t.Fatal("viewer queued", e)
	}
	if out, e := s.Enqueue(ctx, ids["probe-outsider"], f.Project, planID, in, auth); e == nil || out.ID != "" {
		t.Fatal("outsider queued")
	}
	if _, e := s.Enqueue(ctx, editor, f.Project, planID, in, auth); !errors.Is(e, fault.Denied) {
		t.Fatal("inherited creator asset access", e)
	}
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"userId": editor, "resourceId": f.Asset}, owner)
	run, e := s.Enqueue(ctx, editor, f.Project, planID, in, auth)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Cancel(ctx, viewer, f.Project, run.ID); !errors.Is(e, fault.Denied) {
		t.Fatal("viewer cancelled", e)
	}
	var ownerID string
	if e = pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&ownerID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Begin(ctx, ownerID, f.Project, run.ID, cap, auth); !errors.Is(e, fault.Denied) {
		t.Fatal("execution actor replaced", e)
	}
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, owner, origin), 204)
	if out, e := s.Get(ctx, editor, f.Project, run.ID, auth); !errors.Is(e, fault.Denied) || out.AssetID != "" {
		t.Fatal("revoked asset leaked", e)
	}
	if _, e = s.Begin(ctx, editor, f.Project, run.ID, cap, auth); !errors.Is(e, fault.Denied) {
		t.Fatal("revoked asset dispatched", e)
	}
	if e = s.Cancel(ctx, editor, f.Project, run.ID); e != nil {
		t.Fatal("safe queued cleanup denied", e)
	}
	postID(t, srv, "/api/admin/grants", map[string]any{"userId": editor, "resourceId": f.Asset}, owner)
	in.IdempotencyKey = uuid.NewString()
	run, e = s.Enqueue(ctx, editor, f.Project, planID, in, auth)
	if e != nil {
		t.Fatal(e)
	}
	d, e := s.Begin(ctx, editor, f.Project, run.ID, cap, auth)
	if e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "PUT", base+"/members/"+editor, map[string]any{"role": "viewer", "version": memberVersion(t, srv, owner, f.Project)}, owner, origin), 200)
	if e = s.Complete(ctx, f.Project, run.ID, d.ClaimToken, probeReceipt(t, d), cap, auth); !errors.Is(e, fault.Denied) {
		t.Fatal("demoted actor completed", e)
	}
	if e = s.Cancel(ctx, ownerID, f.Project, run.ID); e != nil {
		t.Fatal(e)
	}
	// Nullable SQL fields must not bypass the state constraints.
	for _, query := range []string{`UPDATE release_probe_steps SET request_sha256=NULL WHERE run_id=$1`, `UPDATE release_probe_steps SET deadline=NULL WHERE run_id=$1`, `UPDATE release_probe_steps SET state='succeeded',receipt='{}',receipt_sha256=NULL WHERE run_id=$1`} {
		if _, e = pool.Exec(ctx, query, run.ID); e == nil {
			t.Fatal("invalid persisted state accepted", query)
		}
	}
	// Public trigger coverage lives in project_probes_test.go.
}

func TestProjectProbeRunsDurabilityAndIdempotency(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	cookie := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, cookie, "probe-durable")
	base := "/api/projects/" + f.Project
	response := call(t, srv.URL, "POST", base+"/plans", f.Input, cookie, origin)
	expect(t, response, 200)
	plan := object(t, response)
	planID := plan["id"].(string)
	sha := plan["snapshotSha256"].(string)
	var actor string
	if err := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	s := a.projectProbeStore()
	auth := probeAuthorization(a)
	in := projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: sha, AssetID: f.Asset}
	before := memberVersion(t, srv, cookie, f.Project)
	var wg sync.WaitGroup
	results := make(chan projectrelease.ProbeRun, 2)
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := s.Enqueue(ctx, actor, f.Project, planID, in, auth)
			results <- r
			errs <- e
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var run projectrelease.ProbeRun
	for r := range results {
		if run.ID != "" && run.ID != r.ID {
			t.Fatal("duplicate idempotent run")
		}
		run = r
	}
	if run.State != projectrunner.Queued || run.Request != nil {
		t.Fatal("fake dispatch")
	}
	if memberVersion(t, srv, cookie, f.Project) != before {
		t.Fatal("run changed project configuration")
	}
	var count int
	countRows := func(query string, args ...any) int {
		t.Helper()
		if e := pool.QueryRow(ctx, query, args...).Scan(&count); e != nil {
			t.Fatal(e)
		}
		return count
	}
	if countRows(`SELECT count(*) FROM release_probe_events WHERE run_id=$1`, run.ID) != 1 {
		t.Fatal("duplicate queue event")
	}
	other := in
	other.SnapshotSHA256 = strings.Repeat("0", 64)
	if _, e := s.Enqueue(ctx, actor, f.Project, planID, other, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("key rebound", e)
	}
	other = in
	other.IdempotencyKey = uuid.NewString()
	if _, e := s.Enqueue(ctx, actor, f.Project, planID, other, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("active asset not excluded", e)
	}
	expect(t, call(t, srv.URL, "DELETE", base+"/plans/"+planID, nil, cookie, origin), 409)
	cap := probeCapability()
	dispatches := make(chan projectrelease.ProbeDispatch, 2)
	errorsOut := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, e := s.Begin(ctx, actor, f.Project, run.ID, cap, auth)
			dispatches <- d
			errorsOut <- e
		}()
	}
	wg.Wait()
	close(dispatches)
	close(errorsOut)
	good, bad := 0, 0
	for e := range errorsOut {
		if e == nil {
			good++
		} else if errors.Is(e, fault.Conflict) {
			bad++
		} else {
			t.Fatal(e)
		}
	}
	if good != 1 || bad != 1 {
		t.Fatal("duplicate dispatch", good, bad)
	}
	var dispatch projectrelease.ProbeDispatch
	for d := range dispatches {
		if d.ClaimToken != "" {
			dispatch = d
		} else if d.Request.Binding.RequestID != "" {
			t.Fatal("failed dispatch leaked request")
		}
	}
	// A second connection observes dispatch state immediately after Begin returns.
	if countRows(`SELECT count(*) FROM release_probe_steps WHERE run_id=$1 AND state='running' AND request IS NOT NULL`, run.ID) != 1 {
		t.Fatal("uncommitted dispatch")
	}
	raw := probeReceipt(t, dispatch)
	if e := s.Complete(ctx, f.Project, run.ID, uuid.NewString(), raw, cap, auth); !errors.Is(e, fault.Denied) {
		t.Fatal("wrong claim", e)
	}
	wrongCap := cap
	wrongCap.RunnerID = uuid.NewString()
	if e := s.Complete(ctx, f.Project, run.ID, dispatch.ClaimToken, raw, wrongCap, auth); !errors.Is(e, fault.Denied) {
		t.Fatal("wrong runner", e)
	}
	wrongReceipt := strings.Replace(string(raw), `"leaseEpoch":1`, `"leaseEpoch":2`, 1)
	if e := s.Complete(ctx, f.Project, run.ID, dispatch.ClaimToken, []byte(wrongReceipt), cap, auth); e == nil {
		t.Fatal("old epoch")
	}
	if e := s.Complete(ctx, f.Project, run.ID, dispatch.ClaimToken, raw, cap, auth); e != nil {
		t.Fatal(e)
	}
	if e := s.Complete(ctx, f.Project, run.ID, dispatch.ClaimToken, raw, cap, auth); e != nil {
		t.Fatal("lost acknowledgement not idempotent", e)
	}
	if countRows(`SELECT count(*) FROM release_probe_events WHERE run_id=$1`, run.ID) != 3 {
		t.Fatal("duplicate completion event")
	}
	got, e := s.Get(ctx, actor, f.Project, run.ID, auth)
	if e != nil || got.State != projectrunner.Succeeded || got.Receipt == nil {
		t.Fatal(got, e)
	}
	if _, e = s.Begin(ctx, actor, f.Project, run.ID, cap, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("terminal requeued")
	}
	if _, e = s.Enqueue(ctx, actor, f.Project, planID, other, auth); e != nil {
		t.Fatal("confirmed terminal did not release asset", e)
	}
	var stored string
	if e = pool.QueryRow(ctx, `SELECT request::text||receipt::text FROM release_probe_steps WHERE run_id=$1`, run.ID).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(stored, "PLAN_SECRET_MUST_NEVER_LEAK") || strings.Contains(stored, "192.0.2.10") || strings.Contains(stored, dispatch.ClaimToken) {
		t.Fatal("wire persisted secrets or connection identity")
	}
}

func TestProjectProbeRunsAuditCancellationAndRestore(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	cookie := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, cookie, "probe-rollback")
	base := "/api/projects/" + f.Project
	r := call(t, srv.URL, "POST", base+"/plans", f.Input, cookie, origin)
	expect(t, r, 200)
	plan := object(t, r)
	planID := plan["id"].(string)
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	s := a.projectProbeStore()
	auth := probeAuthorization(a)
	cap := probeCapability()
	in := projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}
	query := func(sql string, args ...any) {
		t.Helper()
		if _, e := pool.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	reject := func() {
		query(`CREATE OR REPLACE FUNCTION reject_probe_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.probes.%' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_probe_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_probe_audit();`)
	}
	allow := func() { query(`DROP TRIGGER reject_probe_audit ON operation_logs`) }
	reject()
	if out, e := s.Enqueue(ctx, actor, f.Project, planID, in, auth); e == nil || out.ID != "" {
		t.Fatal("queue audit rollback")
	}
	allow()
	var count int
	if e := pool.QueryRow(ctx, `SELECT count(*) FROM release_probe_runs`).Scan(&count); e != nil || count != 0 {
		t.Fatal("orphaned run", e)
	}
	run, e := s.Enqueue(ctx, actor, f.Project, planID, in, auth)
	if e != nil {
		t.Fatal(e)
	}
	reject()
	if d, e := s.Begin(ctx, actor, f.Project, run.ID, cap, auth); e == nil || d.ClaimToken != "" || d.Request.Binding.RunID != "" {
		t.Fatal("uncommitted request escaped")
	}
	allow()
	got, e := s.Get(ctx, actor, f.Project, run.ID, auth)
	if e != nil || got.State != projectrunner.Queued {
		t.Fatal("dispatch rollback", e)
	}
	reject()
	if e = s.Cancel(ctx, actor, f.Project, run.ID); e == nil {
		t.Fatal("cancel audit ignored")
	}
	allow()
	if e = s.Cancel(ctx, actor, f.Project, run.ID); e != nil {
		t.Fatal(e)
	}
	in.IdempotencyKey = uuid.NewString()
	run, e = s.Enqueue(ctx, actor, f.Project, planID, in, auth)
	if e != nil {
		t.Fatal(e)
	}
	d, e := s.Begin(ctx, actor, f.Project, run.ID, cap, auth)
	if e != nil {
		t.Fatal(e)
	}
	raw := probeReceipt(t, d)
	reject()
	if e = s.Complete(ctx, f.Project, run.ID, d.ClaimToken, raw, cap, auth); e == nil {
		t.Fatal("completion audit ignored")
	}
	allow()
	got, e = s.Get(ctx, actor, f.Project, run.ID, auth)
	if e != nil || got.State != projectrunner.Running || got.Receipt != nil {
		t.Fatal("receipt rollback", e)
	}
	// Archive still permits safe cancellation, but never releases an unknown hold.
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": true, "version": memberVersion(t, srv, cookie, f.Project)}, cookie, origin), 200)
	if e = s.Cancel(ctx, actor, f.Project, run.ID); e != nil {
		t.Fatal(e)
	}
	got, e = s.Get(ctx, actor, f.Project, run.ID, auth)
	if e != nil || got.State != projectrunner.Unknown {
		t.Fatal("cancel pretended remote stop", e)
	}
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": false, "version": memberVersion(t, srv, cookie, f.Project)}, cookie, origin), 200)
	if e = s.Complete(ctx, f.Project, run.ID, d.ClaimToken, raw, cap, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("late result overwrote unknown", e)
	}
	in.IdempotencyKey = uuid.NewString()
	if _, e = s.Enqueue(ctx, actor, f.Project, planID, in, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("unknown lost reservation", e)
	}
	// Separate target remains queued, then offline restore cancels it. Unknown is retained.
	f2 := planFixture(t, srv, cookie, "probe-restore")
	response := call(t, srv.URL, "POST", "/api/projects/"+f2.Project+"/plans", f2.Input, cookie, origin)
	expect(t, response, 200)
	p2 := object(t, response)
	in2 := projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: p2["snapshotSha256"].(string), AssetID: f2.Asset}
	queued, e := s.Enqueue(ctx, actor, f2.Project, p2["id"].(string), in2, auth)
	if e != nil {
		t.Fatal(e)
	}
	// Another project's plan cannot reserve the first project's uncertain asset.
	postID(t, srv, "/api/projects/"+f2.Project+"/units/"+f2.Unit+"/targets", map[string]any{"assetId": f.Asset, "version": 4}, cookie)
	f2.Input.Name = "shared-asset"
	f2.Input.UnitVersion = 5
	response = call(t, srv.URL, "POST", "/api/projects/"+f2.Project+"/plans", f2.Input, cookie, origin)
	expect(t, response, 200)
	shared := object(t, response)
	sharedInput := projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: shared["snapshotSha256"].(string), AssetID: f.Asset}
	if _, e = s.Enqueue(ctx, actor, f2.Project, shared["id"].(string), sharedInput, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("cross-project conflict escaped", e)
	}
	// Build a running third target to exercise restore's running -> unknown path.
	f3 := planFixture(t, srv, cookie, "probe-restore-live")
	response = call(t, srv.URL, "POST", "/api/projects/"+f3.Project+"/plans", f3.Input, cookie, origin)
	expect(t, response, 200)
	p3 := object(t, response)
	live, e := s.Enqueue(ctx, actor, f3.Project, p3["id"].(string), projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: p3["snapshotSha256"].(string), AssetID: f3.Asset}, auth)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Begin(ctx, actor, f3.Project, live.ID, cap, auth); e != nil {
		t.Fatal(e)
	}
	reject()
	if e = a.QuarantineRestoredState(ctx, "probe-restore-fixture"); e == nil {
		t.Fatal("restore audit ignored")
	}
	allow()
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM restore_quarantine WHERE id='probe-restore-fixture'`).Scan(&count); e != nil || count != 0 {
		t.Fatal("partial quarantine", e)
	}
	if e = a.QuarantineRestoredState(ctx, "probe-restore-fixture"); e != nil {
		t.Fatal(e)
	}
	for _, check := range []struct{ id, state string }{{run.ID, "unknown"}, {queued.ID, "cancelled"}, {live.ID, "unknown"}} {
		var state string
		if e = pool.QueryRow(ctx, `SELECT state FROM release_probe_steps WHERE run_id=$1`, check.id).Scan(&state); e != nil || state != check.state {
			t.Fatal("restore state", state, e)
		}
	}
	if e = a.QuarantineRestoredState(ctx, "probe-restore-fixture"); e != nil {
		t.Fatal(e)
	}
}

func TestProjectProbeRunsAuthorizationExpiryAndTamper(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	cookie := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, cookie, "probe-authorization")
	base := "/api/projects/" + f.Project
	r := call(t, srv.URL, "POST", base+"/plans", f.Input, cookie, origin)
	expect(t, r, 200)
	plan := object(t, r)
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	s := a.projectProbeStore()
	auth := probeAuthorization(a)
	cap := probeCapability()
	in := projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}
	planID := plan["id"].(string)
	deny := func(context.Context, string, string) error { return fault.Denied }
	if _, e := s.Enqueue(ctx, actor, f.Project, planID, in, deny); !errors.Is(e, fault.Denied) {
		t.Fatal(e)
	}
	if _, e := s.Enqueue(ctx, actor, f.Project, planID, in, nil); e == nil {
		t.Fatal("missing authorization")
	}
	run, e := s.Enqueue(ctx, actor, f.Project, planID, in, auth)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Get(ctx, actor, f.Project, run.ID, deny); !errors.Is(e, fault.Denied) {
		t.Fatal("read after revocation", e)
	}
	if _, e = s.Begin(ctx, actor, f.Project, run.ID, cap, deny); !errors.Is(e, fault.Denied) {
		t.Fatal("dispatch after revocation", e)
	}
	if e = s.Expire(ctx, f.Project, run.ID); e != nil {
		t.Fatal(e)
	}
	got, e := s.Get(ctx, actor, f.Project, run.ID, auth)
	if e != nil || got.State != projectrunner.Queued {
		t.Fatal("premature expiry", e)
	}
	if _, e = pool.Exec(ctx, `UPDATE release_probe_runs SET created_at=now()-interval '20 minutes',queue_until=now()-interval '10 minutes' WHERE id=$1`, run.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Begin(ctx, actor, f.Project, run.ID, cap, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("expired queue dispatched", e)
	}
	if e = s.Expire(ctx, f.Project, run.ID); e != nil {
		t.Fatal(e)
	}
	in.IdempotencyKey = uuid.NewString()
	run, e = s.Enqueue(ctx, actor, f.Project, planID, in, auth)
	if e != nil {
		t.Fatal(e)
	}
	// A pending run cannot dispatch with changed current configuration.
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+f.Environment+"/variables", map[string]any{"version": 2, "items": []any{map[string]any{"name": "PORT", "value": "9999"}}}, cookie, origin), 204)
	if _, e = s.Begin(ctx, actor, f.Project, run.ID, cap, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("stale plan dispatched", e)
	}
	if e = s.Cancel(ctx, actor, f.Project, run.ID); e != nil {
		t.Fatal(e)
	}
	f.Input.Name = "fresh-probe"
	f.Input.EnvironmentVersion = 3
	r = call(t, srv.URL, "POST", base+"/plans", f.Input, cookie, origin)
	expect(t, r, 200)
	plan = object(t, r)
	planID = plan["id"].(string)
	in.SnapshotSHA256 = plan["snapshotSha256"].(string)
	in.IdempotencyKey = uuid.NewString()
	run, e = s.Enqueue(ctx, actor, f.Project, planID, in, auth)
	if e != nil {
		t.Fatal(e)
	}
	d, e := s.Begin(ctx, actor, f.Project, run.ID, cap, auth)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Complete(ctx, f.Project, run.ID, d.ClaimToken, probeReceipt(t, d), cap, deny); !errors.Is(e, fault.Denied) {
		t.Fatal("completion after revocation", e)
	}
	// Move the entire persisted request window into the past, preserving its digest,
	// so expiry is exercised without sleeping or accepting a client-supplied clock.
	q := d.Request
	q.IssuedAt = q.IssuedAt.Add(-2 * time.Minute)
	q.Deadline = q.Deadline.Add(-2 * time.Minute)
	digest, _ := q.Digest()
	raw, _ := json.Marshal(q)
	if _, e = pool.Exec(ctx, `UPDATE release_probe_steps SET request=$2,request_sha256=$3,started_at=$4,deadline=$5 WHERE run_id=$1`, run.ID, raw, digest, q.IssuedAt, q.Deadline); e != nil {
		t.Fatal(e)
	}
	if e = s.Expire(ctx, f.Project, run.ID); e != nil {
		t.Fatal(e)
	}
	got, e = s.Get(ctx, actor, f.Project, run.ID, auth)
	if e != nil || got.State != projectrunner.Unknown {
		t.Fatal("lease expiry requeued", e)
	}
	if _, e = pool.Exec(ctx, `UPDATE release_probe_steps SET request_sha256=repeat('0',64) WHERE run_id=$1`, run.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Get(ctx, actor, f.Project, run.ID, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("corrupt binding read", e)
	}
}
