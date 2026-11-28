package application

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"sync"
	"testing"
)

func TestProjectProbeReconciliationAtomicity(t *testing.T) {
	f := newExpiryFixture(t, 1)
	ctx := context.Background()
	s := f.app.projectProbeStore()
	auth := probeAuthorization(f.app)
	r := f.runs[0]
	in := projectrelease.ProbeReconciliationInput{SnapshotSHA256: r.SnapshotSHA256, Note: "已核对只读探测，允许解除占用", ConfirmReadOnly: true}
	apply := func(input projectrelease.ProbeReconciliationInput) error {
		return f.app.db.Within(ctx, func(c context.Context) error { return s.ReconcileTx(c, f.actor, f.project, r.ID, input, auth) })
	}
	if e := s.ReconcileTx(ctx, f.actor, f.project, r.ID, in, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("missing transaction accepted", e)
	}
	if e := apply(in); !errors.Is(e, fault.Conflict) {
		t.Fatal("queued reconciled", e)
	}
	cap := probeCapability()
	d, e := s.Begin(ctx, f.actor, f.project, r.ID, cap, auth)
	if e != nil {
		t.Fatal(e)
	}
	if e = apply(in); !errors.Is(e, fault.Conflict) {
		t.Fatal("running reconciled", e)
	}
	if e = s.Interrupt(ctx, f.project, r.ID, d.ClaimToken); e != nil {
		t.Fatal(e)
	}
	if e = apply(in); !errors.Is(e, fault.Conflict) {
		t.Fatal("live deadline released", e)
	}
	f.pastDispatch(t, d)
	for _, note := range []string{" ", strings.Repeat("界", 1001), "bad\x00note"} {
		bad := in
		bad.Note = note
		if e = apply(bad); !errors.Is(e, fault.Invalid) {
			t.Fatal("bad note accepted", e)
		}
	}
	bad := in
	bad.ConfirmReadOnly = false
	if e = apply(bad); !errors.Is(e, fault.Invalid) {
		t.Fatal("unconfirmed release", e)
	}
	bad = in
	bad.SnapshotSHA256 = strings.Repeat("0", 64)
	if e = apply(bad); !errors.Is(e, fault.Conflict) {
		t.Fatal("wrong snapshot released", e)
	}
	f.exec(t, `CREATE FUNCTION reject_probe_review() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.probes.reconciled' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_probe_review BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_probe_review();`)
	if e = apply(in); e == nil {
		t.Fatal("audit failure ignored")
	}
	var released bool
	var count int
	if e = f.pool.QueryRow(ctx, `SELECT reconciled_at IS NOT NULL FROM release_probe_steps WHERE run_id=$1`, r.ID).Scan(&released); e != nil || released {
		t.Fatal("partial release", e)
	}
	if e = f.pool.QueryRow(ctx, `SELECT count(*) FROM release_probe_events WHERE run_id=$1 AND reason='reservation_released'`, r.ID).Scan(&count); e != nil || count != 0 {
		t.Fatal("partial event", e)
	}
	next := projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: r.SnapshotSHA256, AssetID: r.AssetID}
	if _, e = s.Enqueue(ctx, f.actor, f.project, r.PlanID, next, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("failed audit released reservation", e)
	}
	f.exec(t, `DROP TRIGGER reject_probe_review ON operation_logs`)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- apply(in) }()
	}
	wg.Wait()
	close(errs)
	for e = range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if e = f.pool.QueryRow(ctx, `SELECT count(*) FROM release_probe_events WHERE run_id=$1 AND reason='reservation_released'`, r.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal("non-idempotent event", e, count)
	}
	if e = f.pool.QueryRow(ctx, `SELECT count(*) FROM operation_logs WHERE action='project.probes.reconciled'`).Scan(&count); e != nil || count != 1 {
		t.Fatal("non-idempotent audit", e, count)
	}
	got, e := s.Get(ctx, f.actor, f.project, r.ID, auth)
	if e != nil || got.State != projectrunner.Unknown || got.ReconciledAt == nil || got.ReconciliationNote != in.Note || got.Reason != "dispatch_result_unknown" {
		t.Fatal("outcome rewritten", e, got.State)
	}
	d.Request = *got.Request
	if e = s.Complete(ctx, f.project, r.ID, d.ClaimToken, probeReceipt(t, d), cap, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("late receipt accepted", e)
	}
	bad = in
	bad.Note = "different"
	if e = apply(bad); !errors.Is(e, fault.Conflict) {
		t.Fatal("review overwritten", e)
	}
	newRun, e := s.Enqueue(ctx, f.actor, f.project, r.PlanID, next, auth)
	if e != nil {
		t.Fatal("reservation not released", e)
	}
	if _, e = s.Enqueue(ctx, f.actor, f.project, r.PlanID, projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: r.SnapshotSHA256, AssetID: r.AssetID}, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("new run lost exclusion", e)
	}
	// Strict schema rejects partial metadata, release on queued work, and invalid events.
	for _, sql := range []string{
		`UPDATE release_probe_steps SET reconciliation_note=NULL WHERE run_id=$1`,
		`UPDATE release_probe_steps SET reconciled_at=deadline-interval '1 second' WHERE run_id=$1`,
		`INSERT INTO release_probe_events(run_id,from_state,to_state,reason) VALUES($1,'unknown','succeeded','reservation_released')`,
	} {
		if _, e = f.pool.Exec(ctx, sql, r.ID); e == nil {
			t.Fatal("invalid reconciliation accepted")
		}
	}
	if _, e = f.pool.Exec(ctx, `UPDATE release_probe_steps SET reconciled_at=clock_timestamp(),reconciled_by=$2,reconciliation_note='invalid' WHERE run_id=$1`, newRun.ID, f.actor); e == nil {
		t.Fatal("queued release accepted")
	}
	if e = f.app.QuarantineRestoredState(ctx, "probe-reconciliation-restore"); e != nil {
		t.Fatal(e)
	}
	got, e = s.Get(ctx, f.actor, f.project, r.ID, auth)
	if e != nil || got.ReconciledAt == nil || got.ReconciliationNote != in.Note || got.State != projectrunner.Unknown {
		t.Fatal("restore lost review", e)
	}
	if f.state(t, newRun.ID) != "cancelled" {
		t.Fatal("restore resumed new work")
	}
}

func TestProjectProbeReconciliationHTTP(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "probe-reconcile-http")
	base := "/api/projects/" + f.Project
	response := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, response, 200)
	plan := object(t, response)
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	s := a.projectProbeStore()
	auth := probeAuthorization(a)
	r, e := s.Enqueue(ctx, actor, f.Project, plan["id"].(string), projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}, auth)
	if e != nil {
		t.Fatal(e)
	}
	d, e := s.Begin(ctx, actor, f.Project, r.ID, probeCapability(), auth)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Interrupt(ctx, f.Project, r.ID, d.ClaimToken); e != nil {
		t.Fatal(e)
	}
	rp := base + "/probe-runs/" + r.ID
	path := rp + "/reconcile"
	body := map[string]any{"snapshotSha256": r.SnapshotSHA256, "note": "REVIEW_PRIVATE_NOTE 核对只读范围并允许解除占用", "confirmReadOnly": true, "password": testPassword}
	expect(t, call(t, srv.URL, "POST", path, body, owner, "http://evil.invalid"), 403)
	expect(t, call(t, srv.URL, "POST", path, body, owner, origin), 409)
	x := expiryFixture{pool: pool}
	x.pastDispatch(t, d)
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "probe reconciliation", "permissions": []string{"project.manage"}}, owner)
	ids := map[string]string{}
	for _, name := range []string{"review-viewer", "review-editor", "review-outsider"} {
		ids[name] = postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	addProjectMember(t, srv, owner, f.Project, "review-viewer", "viewer")
	addProjectMember(t, srv, owner, f.Project, "review-editor", "maintainer")
	viewer := loginAs(t, srv, "review-viewer")
	editor := loginAs(t, srv, "review-editor")
	outsider := loginAs(t, srv, "review-outsider")
	expect(t, call(t, srv.URL, "POST", path, body, viewer, origin), 403)
	expect(t, call(t, srv.URL, "POST", path, body, editor, origin), 403)
	expect(t, call(t, srv.URL, "POST", path, body, outsider, origin), 404)
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"userId": ids["review-editor"], "resourceId": f.Asset}, owner)
	response = call(t, srv.URL, "GET", rp, nil, editor, "")
	expect(t, response, 200)
	if object(t, response)["canReconcile"] != true {
		t.Fatal("maintainer cannot review")
	}
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", path, body, editor, origin), 403)
	body["password"] = "wrong"
	expect(t, call(t, srv.URL, "POST", path, body, owner, origin), 400)
	body["password"] = testPassword
	secret, _, owner := enroll(t, srv, owner)
	expect(t, call(t, srv.URL, "POST", path, body, owner, origin), 400)
	body["totp"] = consumedAdminTOTP(t, a, secret)
	expect(t, call(t, srv.URL, "POST", path, body, owner, origin), 400)
	// Archived projects may be reconciled without reopening configuration.
	x.exec(t, `UPDATE release_projects SET archived=true WHERE id=$1`, f.Project)
	body["totp"] = freshAdminTOTP(t, a, secret)
	expect(t, call(t, srv.URL, "POST", path, body, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", path, body, owner, origin), 400)
	response = call(t, srv.URL, "GET", rp, nil, owner, "")
	expect(t, response, 200)
	v := object(t, response)
	if v["state"] != "unknown" || v["reconciledAt"] == nil || v["canReconcile"] != false || v["reconciledByMe"] != true || v["reconciliationNote"] != body["note"] {
		t.Fatal("bad review view", v)
	}
	response = call(t, srv.URL, "GET", rp, nil, viewer, "")
	expect(t, response, 200)
	if strings.Contains(string(response.body), "REVIEW_PRIVATE_NOTE") || object(t, response)["asset"] != nil {
		t.Fatal("note leaked after asset denial")
	}
	response = call(t, srv.URL, "GET", base+"/plans/"+r.PlanID+"/probe-runs", nil, editor, "")
	expect(t, response, 200)
	if strings.Contains(string(response.body), "REVIEW_PRIVATE_NOTE") {
		t.Fatal("list note leaked")
	}
	var audit string
	if e = pool.QueryRow(ctx, `SELECT details::text FROM operation_logs WHERE action='project.probes.reconciled'`).Scan(&audit); e != nil {
		t.Fatal(e)
	}
	for _, sensitive := range []string{testPassword, "REVIEW_PRIVATE_NOTE", body["totp"].(string)} {
		if strings.Contains(audit, sensitive) {
			t.Fatal("audit copied private input")
		}
	}
}
