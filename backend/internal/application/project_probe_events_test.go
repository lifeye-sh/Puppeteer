package application

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"testing"
)

func TestProjectProbeEventsHTTP(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "probe-events")
	base := "/api/projects/" + f.Project
	resp := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, resp, 200)
	plan := object(t, resp)
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	s := a.projectProbeStore()
	auth := probeAuthorization(a)
	cap := probeCapability()
	create := func() projectrelease.ProbeRun {
		t.Helper()
		r, e := s.Enqueue(ctx, actor, f.Project, plan["id"].(string), projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}, auth)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	read := func(r projectrelease.ProbeRun, cookie *http.Cookie, states ...string) map[string]any {
		t.Helper()
		response := call(t, srv.URL, "GET", base+"/probe-runs/"+r.ID, nil, cookie, "")
		expect(t, response, 200)
		v := object(t, response)
		events := v["events"].([]any)
		if len(events) != len(states) {
			t.Fatal("event count", events)
		}
		previous := ""
		for i, item := range events {
			e := item.(map[string]any)
			if len(e) != 5 || e["sequence"] != float64(i+1) || e["fromState"] != previous || e["toState"] != states[i] || e["createdAt"] == "" {
				t.Fatal("invalid event projection", e)
			}
			previous = states[i]
		}
		raw, _ := json.Marshal(events)
		for _, private := range []string{f.Asset, actor, "PLAN_SECRET_MUST_NEVER_LEAK", "EVENT_PRIVATE_NOTE", "claimToken", "runnerId", "requestId"} {
			if strings.Contains(string(raw), private) {
				t.Fatal("event leaked private data", private)
			}
		}
		return v
	}
	r := create()
	read(r, owner, "queued")
	d, e := s.Begin(ctx, actor, f.Project, r.ID, cap, auth)
	if e != nil {
		t.Fatal(e)
	}
	read(r, owner, "queued", "running")
	for i := 0; i < 2; i++ {
		if e = s.Complete(ctx, f.Project, r.ID, d.ClaimToken, probeReceipt(t, d), cap, auth); e != nil {
			t.Fatal(e)
		}
	}
	read(r, owner, "queued", "running", "succeeded")
	// Clock movement cannot reorder events; database identities do not reach JS.
	if _, e = pool.Exec(ctx, `UPDATE release_probe_events SET created_at=CASE WHEN from_state='' THEN clock_timestamp()+interval '1 day' ELSE created_at END WHERE run_id=$1`, r.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Exec(ctx, `SELECT setval(pg_get_serial_sequence('release_probe_events','id'),9007199254740993)`); e != nil {
		t.Fatal(e)
	}
	read(r, owner, "queued", "running", "succeeded")
	for _, code := range []string{"probe_failed", "permission_denied", "unsupported"} {
		r = create()
		d, e = s.Begin(ctx, actor, f.Project, r.ID, cap, auth)
		if e != nil {
			t.Fatal(e)
		}
		var receipt projectrunner.Receipt
		if e = json.Unmarshal(probeReceipt(t, d), &receipt); e != nil {
			t.Fatal(e)
		}
		receipt.State = projectrunner.Failed
		receipt.Evidence = nil
		receipt.FailureCode = code
		raw, _ := json.Marshal(receipt)
		if e = s.Complete(ctx, f.Project, r.ID, d.ClaimToken, raw, cap, auth); e != nil {
			t.Fatal(e)
		}
		v := read(r, owner, "queued", "running", "failed")
		if v["events"].([]any)[2].(map[string]any)["reason"] != code {
			t.Fatal("failure reason lost")
		}
	}
	r = create()
	if e = s.Cancel(ctx, actor, f.Project, r.ID); e != nil {
		t.Fatal(e)
	}
	read(r, owner, "queued", "cancelled")
	r = create()
	if _, e = pool.Exec(ctx, `UPDATE release_probe_runs SET created_at=clock_timestamp()-interval '20 minutes',queue_until=clock_timestamp()-interval '10 minutes' WHERE id=$1`, r.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.Expire(ctx, f.Project, r.ID); e != nil {
		t.Fatal(e)
	}
	v := read(r, owner, "queued", "cancelled")
	if v["events"].([]any)[1].(map[string]any)["reason"] != "queue_expired" {
		t.Fatal("queue expiry missing")
	}
	r = create()
	d, e = s.Begin(ctx, actor, f.Project, r.ID, cap, auth)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Cancel(ctx, actor, f.Project, r.ID); e != nil {
		t.Fatal(e)
	}
	read(r, owner, "queued", "running", "unknown")
	x := expiryFixture{pool: pool}
	x.pastDispatch(t, d)
	if e = a.db.Within(ctx, func(c context.Context) error {
		return s.ReconcileTx(c, actor, f.Project, r.ID, projectrelease.ProbeReconciliationInput{SnapshotSHA256: r.SnapshotSHA256, Note: "EVENT_PRIVATE_NOTE", ConfirmReadOnly: true}, auth)
	}); e != nil {
		t.Fatal(e)
	}
	v = read(r, owner, "queued", "running", "unknown", "unknown")
	if v["reason"] != "cancel_requested_after_dispatch" || v["events"].([]any)[3].(map[string]any)["reason"] != "reservation_released" {
		t.Fatal("reconciliation overwrote outcome")
	}
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "event readers", "permissions": []string{"project.manage"}}, owner)
	viewerID := postID(t, srv, "/api/admin/users", userInput("events-viewer", []string{role}, nil), owner)
	postID(t, srv, "/api/admin/users", userInput("events-outsider", []string{role}, nil), owner)
	addProjectMember(t, srv, owner, f.Project, "events-viewer", "viewer")
	viewer := loginAs(t, srv, "events-viewer")
	outsider := loginAs(t, srv, "events-outsider")
	v = read(r, viewer, "queued", "running", "unknown", "unknown")
	if v["asset"] != nil || v["reconciliationNote"] != nil || v["redacted"] != true {
		t.Fatal("asset denial bypassed")
	}
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"userId": viewerID, "resourceId": f.Asset}, owner)
	v = read(r, viewer, "queued", "running", "unknown", "unknown")
	if v["reconciliationNote"] != "EVENT_PRIVATE_NOTE" {
		t.Fatal("authorized note missing")
	}
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, owner, origin), 204)
	v = read(r, viewer, "queued", "running", "unknown", "unknown")
	if v["reconciliationNote"] != nil {
		t.Fatal("revoked note remained")
	}
	expect(t, call(t, srv.URL, "GET", base+"/probe-runs/"+r.ID, nil, outsider, ""), 404)
	expect(t, call(t, srv.URL, "GET", "/api/projects/"+uuid.NewString()+"/probe-runs/"+r.ID, nil, owner, ""), 404)
	if _, e = pool.Exec(ctx, `DELETE FROM release_project_members WHERE project_id=$1 AND user_id=$2`, f.Project, viewerID); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", base+"/probe-runs/"+r.ID, nil, viewer, ""), 404)
	// Never silently truncate or invent a timeline for inconsistent stored data.
	if _, e = pool.Exec(ctx, `DELETE FROM release_probe_events WHERE run_id=$1 AND reason='reservation_released'`, r.ID); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", base+"/probe-runs/"+r.ID, nil, owner, ""), 409)
	if _, e = pool.Exec(ctx, `INSERT INTO release_probe_events(run_id,from_state,to_state,reason) SELECT $1,'','queued','' FROM generate_series(1,5)`, r.ID); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", base+"/probe-runs/"+r.ID, nil, owner, ""), 409)
}

func TestProjectProbeEventsRestoreAndExpiry(t *testing.T) {
	f := newExpiryFixture(t, 3)
	ctx := context.Background()
	s := f.app.projectProbeStore()
	auth := probeAuthorization(f.app)
	for _, r := range f.runs[:2] {
		d, e := s.Begin(ctx, f.actor, f.project, r.ID, probeCapability(), auth)
		if e != nil {
			t.Fatal(e)
		}
		f.pastDispatch(t, d)
	}
	if e := s.Expire(ctx, f.project, f.runs[0].ID); e != nil {
		t.Fatal(e)
	}
	if e := f.app.QuarantineRestoredState(ctx, "probe-events-restore"); e != nil {
		t.Fatal(e)
	}
	for i, r := range f.runs {
		e := f.app.db.Within(ctx, func(c context.Context) error {
			h, e := s.Inspect(c, f.actor, f.project, r.ID)
			if e != nil {
				return e
			}
			last := h.Events[len(h.Events)-1]
			reason := "restored_requires_review"
			state := projectrunner.Unknown
			if i == 0 {
				reason = "dispatch_result_unknown"
			}
			if i == 2 {
				state = projectrunner.Cancelled
			}
			if last.Reason != reason || last.ToState != state {
				t.Fatal("restore/expiry event lost", last)
			}
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
	}
}
