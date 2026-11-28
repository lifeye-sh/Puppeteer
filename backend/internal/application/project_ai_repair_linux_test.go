//go:build linux

package application

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestProjectAIRepairDecision(t *testing.T) {
	id := uuid.NewString()
	good := `{"caseId":"` + id + `","action":"restart_service","reason":"service_health"}`
	for _, v := range []string{good, "```json\n" + good + "\n```"} {
		if _, e := parseRepairDecision(v, id); e != nil {
			t.Fatal(e)
		}
	}
	for _, v := range []string{good + good, strings.Replace(good, id, uuid.NewString(), 1), strings.Replace(good, "restart_service", "shell", 1), strings.Replace(good, "service_health", "free text", 1), strings.Replace(good, "}", `,"command":"bad"}`, 1), strings.Replace(good, "{", `{"action":"discarded",`, 1), strings.Replace(good, "caseId", "CaseID", 1)} {
		if _, e := parseRepairDecision(v, id); e == nil {
			t.Fatal("unexpected model output accepted", v)
		}
	}
}

func TestProjectAIRepairFromModelToAgentReceipt(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "repair-agent")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	plan := base + "/plans/" + f.Plan
	path := plan + "/ai-repairs"
	empty := map[string]any{}
	runID := postID(t, srv, plan+"/file-runs", f.Input, owner)
	// Keep the Agent's real durable activation and deliberately lose its first control-plane receipt.
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_repair_test_success() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.files.succeeded' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$;
 CREATE TRIGGER reject_repair_test_success BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_repair_test_success()`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+runID+"/start", empty, owner, origin), 503)
	if _, e := pool.Exec(ctx, "DROP TRIGGER reject_repair_test_success ON operation_logs"); e != nil {
		t.Fatal(e)
	}
	var generated atomic.Value
	generated.Store("{}")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		for _, secret := range []string{f.Agent.DeviceKey, f.Directory, f.Project, f.Asset} {
			if strings.Contains(string(raw), secret) {
				t.Error("undeclared input disclosed to model")
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": generated.Load().(string)}}}})
	}))
	defer model.Close()
	profile := postID(t, srv, "/api/admin/ai/profiles", map[string]any{"name": "repair-model", "baseUrl": model.URL, "model": "fixture", "allowPrivate": true, "enabled": true, "maxOutputTokens": 256}, owner)
	expect(t, call(t, srv.URL, "PUT", "/api/admin/ai/settings", map[string]any{"enabled": true, "readonlyEnabled": true, "version": 1}, owner, origin), 200)
	convo := postID(t, srv, "/api/ai/conversations", map[string]any{"profileId": profile, "title": "修复建议", "contextType": "project-unit", "contextId": f.Unit}, owner)
	grant := func(allowed string, automatic bool) string {
		t.Helper()
		id := uuid.NewString()
		in := repairGrant{ID: id, Source: runID, Allowed: allowed, Snapshot: f.Input.SnapshotSHA256, Automatic: automatic}
		expect(t, call(t, srv.URL, "POST", path, in, owner, origin), 204)
		expect(t, call(t, srv.URL, "POST", path, in, owner, origin), 204)
		return id
	}
	read := func(id string) repairCase {
		t.Helper()
		resp := call(t, srv.URL, "GET", path, nil, owner, origin)
		expect(t, resp, 200)
		var data struct{ Items []repairCase }
		decodeTest(t, resp.body, &data)
		for _, v := range data.Items {
			if v.ID == id {
				return v
			}
		}
		t.Fatal("missing case", id)
		return repairCase{}
	}
	send := func(id, action string) {
		t.Helper()
		v := read(id)
		out, _ := json.Marshal(repairDecision{CaseID: id, Action: action, Reason: "uncertain_result"})
		generated.Store(string(out))
		preview := call(t, srv.URL, "GET", "/api/ai/context?type=project-unit&targetId="+f.Unit, nil, owner, origin)
		expect(t, preview, 200)
		resp := call(t, srv.URL, "POST", "/api/ai/conversations/"+convo+"/messages", map[string]any{"text": v.Prompt, "contextDigest": object(t, preview)["digest"], "clientMessageId": uuid.NewString()}, owner, origin)
		expect(t, resp, 200)
		if object(t, resp)["state"] != "succeeded" {
			t.Fatal(string(resp.body))
		}
	}
	cancelled := grant("advice", false)
	expect(t, call(t, srv.URL, "POST", path+"/"+cancelled+"/cancel", empty, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", path+"/"+cancelled+"/execute", empty, owner, origin), 409)
	outside := grant("advice", false)
	expect(t, call(t, srv.URL, "POST", path+"/"+outside+"/analyze", empty, owner, origin), 409)
	send(outside, "restart_service")
	expect(t, call(t, srv.URL, "POST", path+"/"+outside+"/analyze", empty, owner, origin), 204)
	if v := read(outside); v.State != "change_required" || v.Turn == "" || v.Model == "" {
		t.Fatal(v)
	}
	expect(t, call(t, srv.URL, "POST", path+"/"+outside+"/execute", empty, owner, origin), 409)
	change := postID(t, srv, path+"/"+outside+"/new-plan", empty, owner)
	if change == f.Plan || postID(t, srv, path+"/"+outside+"/new-plan", empty, owner) != change {
		t.Fatal("expected one new plan")
	}
	expect(t, call(t, srv.URL, "POST", path+"/"+outside+"/new-plan", map[string]string{"releaseVersionId": uuid.NewString()}, owner, origin), 409)
	var n int
	if e := pool.QueryRow(ctx, `SELECT count(*) FROM release_plan_reviews WHERE plan_id=$1`, change).Scan(&n); e != nil || n != 0 {
		t.Fatal("inherited review", n, e)
	}
	id := grant("reconcile_receipt", true)
	if e := a.processNextAIRepair(ctx); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("worker claimed a grant without the operator's consented model reply", e)
	}
	send(id, "reconcile_receipt")
	if e := a.processNextAIRepair(ctx); e != nil {
		t.Fatal(e)
	}
	if e := a.processNextAIRepair(ctx); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("duplicate automatic execution", e)
	}
	for range 2 {
		expect(t, call(t, srv.URL, "POST", path+"/"+id+"/execute", empty, owner, origin), 204)
	}
	if v := read(id); v.State != "dispatched" || v.Outcome != "succeeded" {
		t.Fatal(v)
	}
	var prompt, reply string
	if e := pool.QueryRow(ctx, `SELECT prompt,model_output FROM release_ai_repairs WHERE id=$1`, id).Scan(&prompt, &reply); e != nil || !strings.Contains(prompt, id) || reply != generated.Load().(string) {
		t.Fatal("missing immutable AI evidence", e)
	}
	if e := pool.QueryRow(ctx, `SELECT count(*) FROM operation_logs WHERE action='project.files.reconciled'`).Scan(&n); e != nil || n != 1 {
		t.Fatal("unexpected number of reconciliations", n, e)
	}
	evidence := call(t, srv.URL, "GET", path+"/"+id+"/evidence", nil, owner, origin)
	expect(t, evidence, 200)
	history := object(t, evidence)
	if history["prompt"] != prompt || history["modelOutput"] != reply || history["snapshotSha256"] != f.Input.SnapshotSHA256 || len(history["events"].([]any)) < 5 {
		t.Fatal("incomplete evidence through the project API")
	}
}
