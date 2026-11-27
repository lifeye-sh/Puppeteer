//go:build linux

package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"puppeteer/backend/internal/modules/authorization"
	"puppeteer/backend/internal/modules/projectrelease"
)

type planScheduleFixture struct {
	app        *App
	pool       *pgxpool.Pool
	srv        *httptest.Server
	owner      *http.Cookie
	file       fileFixtureData
	dest, base string
}

func newPlanScheduleFixture(t *testing.T) *planScheduleFixture {
	return newPlanScheduleFixtureWithArtifact(t, nil)
}
func newPlanScheduleFixtureWithArtifact(t *testing.T, data []byte) *planScheduleFixture {
	t.Helper()
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := releaseFileFixture(t, a, srv, owner, "scheduled", nil, data)
	fixture := &planScheduleFixture{pool: pool, app: a, srv: srv, owner: owner, file: f, base: "/api/projects/" + f.Project}
	fixture.dest = fixture.addProductionTarget(t, "prod")
	return fixture
}
func (fixture *planScheduleFixture) addProductionTarget(t *testing.T, slug string) string {
	t.Helper()
	srv, owner, base, f := fixture.srv, fixture.owner, fixture.base, fixture.file
	source := readTargets(t, srv, owner, base+"/plans/"+f.Plan)
	artifact := source["snapshot"].(map[string]any)["artifact"].(map[string]any)
	env := postID(t, srv, base+"/environments", map[string]any{"slug": slug, "name": slug, "tier": "production"}, owner)
	in := unitInput(artifact["componentId"].(string), env)
	in["slug"], in["mode"] = "api-"+slug, "files"
	dest := postID(t, srv, base+"/units", in, owner)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+dest+"/artifact", projectrelease.UnitArtifactInput{Version: 1, ArtifactID: artifact["artifactId"].(string), SHA256: artifact["sha256"].(string)}, owner, origin), 204)
	postID(t, srv, base+"/units/"+dest+"/targets", map[string]any{"assetId": f.Asset, "version": 2}, owner)
	return dest
}
func (f *planScheduleFixture) schedule(t *testing.T, when time.Time) string {
	t.Helper()
	return postID(t, f.srv, f.base+"/plan-schedules", projectrelease.PlanScheduleInput{Name: "预约晋级", UnitID: f.dest, SourcePlanID: f.file.Plan, ScheduledAt: when, IdempotencyKey: uuid.NewString()}, f.owner)
}
func (f *planScheduleFixture) success(t *testing.T) string {
	t.Helper()
	run := postID(t, f.srv, f.base+"/plans/"+f.file.Plan+"/file-runs", f.file.Input, f.owner)
	expect(t, call(t, f.srv.URL, "POST", f.base+"/file-runs/"+run+"/start", map[string]any{}, f.owner, origin), 204)
	return run
}
func (f *planScheduleFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// Move database deadlines together, preserving the UTC ten-minute window.
func (f *planScheduleFixture) makeDue(t *testing.T, id string) {
	t.Helper()
	f.exec(t, `UPDATE release_plan_schedules SET scheduled_at=statement_timestamp()-interval '1 minute',expires_at=statement_timestamp()+interval '9 minutes' WHERE id=$1`, id)
}
func (f *planScheduleFixture) checkScheduleState(t *testing.T, id, state, reason string) {
	t.Helper()
	var gotState, gotReason string
	if err := f.pool.QueryRow(context.Background(), "SELECT state,reason FROM release_plan_schedules WHERE id=$1", id).Scan(&gotState, &gotReason); err != nil || gotState != state || reason != gotReason {
		t.Fatal("schedule state", gotState, gotReason, err)
	}
}

func TestProjectPlanScheduleManagementAndGates(t *testing.T) {
	f := newPlanScheduleFixture(t)
	ctx := context.Background()
	path := f.base + "/plan-schedules"
	r := func(in projectrelease.PlanScheduleInput) result {
		return call(t, f.srv.URL, "POST", path, in, f.owner, origin)
	}
	in := projectrelease.PlanScheduleInput{Name: "周二上线", UnitID: f.dest, SourcePlanID: f.file.Plan, ScheduledAt: time.Now().UTC().Add(time.Hour), IdempotencyKey: uuid.NewString()}
	expect(t, call(t, f.srv.URL, "POST", path, in, f.owner, ""), 403)
	role := postID(t, f.srv, "/api/admin/roles", map[string]any{"name": "schedule members", "permissions": []string{"project.manage"}}, f.owner)
	postID(t, f.srv, "/api/admin/users", userInput("schedule-member", []string{role}, nil), f.owner)
	addProjectMember(t, f.srv, f.owner, f.file.Project, "schedule-member", "maintainer")
	editor := loginAs(t, f.srv, "schedule-member")
	expect(t, call(t, f.srv.URL, "GET", path, nil, editor, origin), 403)
	expect(t, call(t, f.srv.URL, "POST", path, in, editor, origin), 403)
	invalid := in
	invalid.ScheduledAt = time.Now().Add(-time.Hour)
	expect(t, r(invalid), 422)
	invalid = in
	invalid.IdempotencyKey = "bad"
	expect(t, r(invalid), 422)
	invalid = in
	invalid.SourcePlanID = uuid.NewString()
	expect(t, r(invalid), 404)
	invalid = in
	invalid.UnitID = f.file.Unit
	expect(t, r(invalid), 409)

	var wg sync.WaitGroup
	replies := make(chan result, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); replies <- r(in) }()
	}
	wg.Wait()
	close(replies)
	var id string
	for reply := range replies {
		expect(t, reply, 200)
		v := object(t, reply)
		if id != "" && id != v["id"] || v["state"] != "pending" || v["planId"] != "" || v["sourceIp"] != nil {
			t.Fatal(v)
		}
		id = v["id"].(string)
	}
	invalid = in
	invalid.Name = "other request"
	expect(t, r(invalid), 409)
	invalid.IdempotencyKey = uuid.NewString()
	expect(t, r(invalid), 409)
	expect(t, call(t, f.srv.URL, "DELETE", f.base+"/plans/"+f.file.Plan, nil, f.owner, origin), 409)
	cancel := path + "/" + id + "/cancel"
	expect(t, call(t, f.srv.URL, "POST", cancel, map[string]int{"version": 2}, f.owner, origin), 409)
	expect(t, call(t, f.srv.URL, "POST", cancel, map[string]int{"version": 1}, editor, origin), 403)
	f.exec(t, "UPDATE release_projects SET archived=true WHERE id=$1", f.file.Project)
	expect(t, r(invalid), 409)
	expect(t, call(t, f.srv.URL, "POST", cancel, map[string]int{"version": 1}, f.owner, origin), 200)
	f.exec(t, "UPDATE release_projects SET archived=false WHERE id=$1", f.file.Project)
	if got := object(t, r(in)); got["state"] != "canceled" || got["reason"] != "operator_canceled" {
		t.Fatal(got)
	}
	f.checkScheduleState(t, id, "canceled", "operator_canceled")
	apply := func(id string) {
		t.Helper()
		if err := f.app.processPlanSchedule(ctx, projectrelease.PlanScheduleKey{ProjectID: f.file.Project, ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	newID := f.schedule(t, time.Now().Add(time.Hour))
	apply(newID)
	f.checkScheduleState(t, newID, "pending", "")
	f.makeDue(t, newID)
	apply(newID)
	f.checkScheduleState(t, newID, "failed", "promotion_unverified")
	changed := f.schedule(t, time.Now().Add(time.Hour))
	f.exec(t, "UPDATE release_units SET version=version+1 WHERE id=$1", f.dest)
	f.makeDue(t, changed)
	apply(changed)
	f.checkScheduleState(t, changed, "failed", "configuration_changed")
	disabled := f.schedule(t, time.Now().Add(time.Hour))
	f.makeDue(t, disabled)
	f.exec(t, "UPDATE users SET status='disabled' WHERE id=$1", f.file.Actor)
	apply(disabled)
	f.checkScheduleState(t, disabled, "failed", "permission_denied")
	f.exec(t, "UPDATE users SET status='enabled' WHERE id=$1", f.file.Actor)
	var plans, logs int
	err := f.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM release_plans WHERE promotion_source_plan_id=$1::uuid),(SELECT count(*) FROM operation_logs WHERE action='project.plan_schedules.registered' AND details->>'scheduleId'=$2)`, f.file.Plan, id).Scan(&plans, &logs)
	if err != nil || plans != 0 || logs != 1 {
		t.Fatal(plans, logs, err)
	}
}

func TestProjectPlanScheduleUsesTrustedClientIP(t *testing.T) {
	f := newPlanScheduleFixture(t)
	ctx := context.Background()
	// Simulate a trusted ingress forwarding a real management client address.
	config := map[string]json.RawMessage{"ip-extractor": json.RawMessage(`"x-forwarded-for"`), "ip-trust-list": json.RawMessage(`"127.0.0.1/32"`)}
	if err := f.app.db.Within(ctx, func(c context.Context) error {
		_, err := f.app.system.SaveConfiguration(c, nil, config, f.file.Actor)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	in := projectrelease.PlanScheduleInput{Name: "IP policy", UnitID: f.dest, SourcePlanID: f.file.Plan, ScheduledAt: time.Now().Add(time.Hour), IdempotencyKey: uuid.NewString()}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", f.srv.URL+f.base+"/plan-schedules", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	const clientIP = "203.0.113.70"
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", clientIP)
	req.AddCookie(f.owner)
	response, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	out := result{status: response.StatusCode, body: body}
	expect(t, out, 200)
	id := object(t, out)["id"].(string)
	var stored string
	if err = f.pool.QueryRow(ctx, "SELECT host(source_ip) FROM release_plan_schedules WHERE id=$1", id).Scan(&stored); err != nil || stored != clientIP {
		t.Fatal(stored, err)
	}
	f.success(t)
	postID(t, f.srv, "/api/admin/policies/access-policy", authorization.PolicyDocument{Name: "block original network", Enabled: true, UserIDs: []string{f.file.Actor}, ResourceIDs: []string{f.file.Asset}, Mode: "blacklist", Timezone: "UTC", Rules: []authorization.Rule{{Name: "reject address", Enabled: true, Action: "reject", IPs: []string{clientIP + "/32"}}}}, f.owner)
	f.makeDue(t, id)
	if err := f.app.processPlanSchedule(ctx, projectrelease.PlanScheduleKey{ProjectID: f.file.Project, ID: id}); err != nil {
		t.Fatal(err)
	}
	f.checkScheduleState(t, id, "failed", "permission_denied")
	var drafts int
	if err = f.pool.QueryRow(ctx, "SELECT count(*) FROM release_plans WHERE promotion_source_plan_id=$1", f.file.Plan).Scan(&drafts); err != nil || drafts != 0 {
		t.Fatal(drafts, err)
	}
}
