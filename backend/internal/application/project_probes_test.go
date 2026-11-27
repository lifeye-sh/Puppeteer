package application

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"strings"
	"testing"
)

func TestProjectProbesHTTP(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "probe-http")
	base := "/api/projects/" + f.Project
	resp := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, resp, 200)
	plan := object(t, resp)
	path := base + "/plans/" + plan["id"].(string) + "/probe-runs"
	input := map[string]any{"idempotencyKey": uuid.NewString(), "snapshotSha256": plan["snapshotSha256"], "assetId": f.Asset}
	expect(t, call(t, srv.URL, "POST", path, input, owner, "http://evil.invalid"), 403)
	resp = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, resp, 200)
	id := object(t, resp)["id"].(string)
	resp = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, resp, 200)
	if object(t, resp)["id"] != id {
		t.Fatal("duplicate create")
	}
	input["snapshotSha256"] = strings.Repeat("f", 64)
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	input["snapshotSha256"] = plan["snapshotSha256"]
	input["idempotencyKey"] = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	runPath := base + "/probe-runs/" + id
	resp = call(t, srv.URL, "GET", runPath, nil, owner, "")
	expect(t, resp, 200)
	req, _ := http.NewRequest("GET", srv.URL+runPath, nil)
	req.AddCookie(owner)
	headerResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	headerResp.Body.Close()
	if headerResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("cacheable probe")
	}
	view := object(t, resp)
	if view["state"] != "queued" || view["canStart"] != true {
		t.Fatal(view)
	}
	// A disconnected target leaves a durable queued record; nothing is replayed.
	resp = call(t, srv.URL, "POST", runPath+"/start", map[string]any{}, owner, origin)
	if resp.status < 400 {
		t.Fatal("unbound target started")
	}

	resp = call(t, srv.URL, "GET", runPath, nil, owner, "")
	expect(t, resp, 200)
	if object(t, resp)["state"] != "queued" {
		t.Fatal("unbound target dispatched")
	}
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	c := enrolledProbeAgent(t, srv, owner)
	c.ProbeAssetID = f.Asset
	if e := a.bindAgentProbe(ctx, actor, c.AgentID, f.Asset, 1, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	startProbeAgent(t, c)
	expect(t, call(t, srv.URL, "POST", runPath+"/start", map[string]any{"command": "forbidden"}, owner, origin), 400)
	expect(t, call(t, srv.URL, "POST", runPath+"/start", map[string]any{}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", runPath+"/start", map[string]any{}, owner, origin), 409)
	resp = call(t, srv.URL, "GET", runPath, nil, owner, "")
	expect(t, resp, 200)
	view = object(t, resp)
	if view["state"] != "succeeded" || view["evidence"] == nil || view["canStart"] != false {
		t.Fatal(view)
	}
	raw, _ := json.Marshal(view)
	for _, secret := range []string{"claimToken", "runnerId", "requestId", "actorId", "requestSha256", c.DeviceKey, c.AgentID} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("wire binding leaked", secret)
		}
	}
	// Pagination is stable and bounded; cancelled records release reservations.
	for i := 0; i < 26; i++ {
		input["idempotencyKey"] = uuid.NewString()
		resp = call(t, srv.URL, "POST", path, input, owner, origin)
		expect(t, resp, 200)
		next := object(t, resp)["id"].(string)
		expect(t, call(t, srv.URL, "POST", base+"/probe-runs/"+next+"/cancel", map[string]any{}, owner, origin), 204)
	}
	seen := map[string]bool{}
	for _, page := range []string{"1", "2"} {
		resp = call(t, srv.URL, "GET", path+"?page="+page, nil, owner, "")
		expect(t, resp, 200)
		v := object(t, resp)
		items := v["items"].([]any)
		if len(items) > 25 || v["total"] != float64(27) {
			t.Fatal("unbounded history", v)
		}
		for _, item := range items {
			rid := item.(map[string]any)["id"].(string)
			if seen[rid] {
				t.Fatal("duplicate page entry")
			}
			seen[rid] = true
		}
	}
	if len(seen) != 27 {
		t.Fatal("missing history")
	}
	for _, page := range []string{"0", "41", "nope"} {
		expect(t, call(t, srv.URL, "GET", path+"?page="+page, nil, owner, ""), 422)
	}
}

func TestProjectProbesHTTPPermissionsAndCleanup(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "probe-http-access")
	base := "/api/projects/" + f.Project
	resp := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, resp, 200)
	plan := object(t, resp)
	path := base + "/plans/" + plan["id"].(string) + "/probe-runs"
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "probe http members", "permissions": []string{"project.manage"}}, owner)
	ids := map[string]string{}
	for _, name := range []string{"probe-http-viewer", "probe-http-editor", "probe-http-outsider"} {
		ids[name] = postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	addProjectMember(t, srv, owner, f.Project, "probe-http-viewer", "viewer")
	addProjectMember(t, srv, owner, f.Project, "probe-http-editor", "maintainer")
	viewer := loginAs(t, srv, "probe-http-viewer")
	editor := loginAs(t, srv, "probe-http-editor")
	outsider := loginAs(t, srv, "probe-http-outsider")
	input := map[string]any{"idempotencyKey": uuid.NewString(), "snapshotSha256": plan["snapshotSha256"], "assetId": f.Asset}
	expect(t, call(t, srv.URL, "POST", path, input, viewer, origin), 403)
	expect(t, call(t, srv.URL, "POST", path, input, editor, origin), 403)
	expect(t, call(t, srv.URL, "GET", path, nil, outsider, ""), 404)
	resp = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, resp, 200)
	id := object(t, resp)["id"].(string)
	rp := base + "/probe-runs/" + id
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	cap := probeCapability()
	d, e := a.projectProbeStore().Begin(ctx, actor, f.Project, id, cap, probeAuthorization(a))
	if e != nil {
		t.Fatal(e)
	}
	if e = a.projectProbeStore().Complete(ctx, f.Project, id, d.ClaimToken, probeReceipt(t, d), cap, probeAuthorization(a)); e != nil {
		t.Fatal(e)
	}
	resp = call(t, srv.URL, "GET", rp, nil, viewer, "")
	expect(t, resp, 200)
	v := object(t, resp)
	if v["asset"] != nil || v["evidence"] != nil || v["redacted"] != true || v["canCancel"] != false {
		t.Fatal("viewer asset leak", v)
	}
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"userId": ids["probe-http-viewer"], "resourceId": f.Asset}, owner)
	resp = call(t, srv.URL, "GET", rp, nil, viewer, "")
	expect(t, resp, 200)
	if object(t, resp)["evidence"] == nil {
		t.Fatal("authorized evidence missing")
	}
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, owner, origin), 204)
	resp = call(t, srv.URL, "GET", path, nil, viewer, "")
	expect(t, resp, 200)
	v = object(t, resp)["items"].([]any)[0].(map[string]any)
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), f.Asset) || v["evidence"] != nil {
		t.Fatal("revoked history leak")
	}
	expect(t, call(t, srv.URL, "GET", rp, nil, outsider, ""), 404)
	input["idempotencyKey"] = uuid.NewString()
	resp = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, resp, 200)
	id = object(t, resp)["id"].(string)
	rp = base + "/probe-runs/" + id
	if _, e = a.projectProbeStore().Begin(ctx, actor, f.Project, id, probeCapability(), probeAuthorization(a)); e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Exec(ctx, `UPDATE release_projects SET archived=true WHERE id=$1`, f.Project); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", rp+"/cancel", map[string]any{}, viewer, origin), 403)
	expect(t, call(t, srv.URL, "POST", rp+"/cancel", map[string]any{}, editor, origin), 204)
	resp = call(t, srv.URL, "GET", rp, nil, editor, "")
	expect(t, resp, 200)
	v = object(t, resp)
	if v["state"] != "unknown" || v["canStart"] != false || v["canCancel"] != false || v["asset"] != nil {
		t.Fatal("unsafe cancellation", v)
	}
	var held bool
	if e = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM release_probe_steps WHERE asset_id=$1 AND state='unknown')`, f.Asset).Scan(&held); e != nil || !held {
		t.Fatal("unknown hold released", e)
	}
	if _, e = pool.Exec(ctx, `DELETE FROM release_project_members WHERE project_id=$1 AND user_id=$2`, f.Project, ids["probe-http-editor"]); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", rp, nil, editor, ""), 404)
}
