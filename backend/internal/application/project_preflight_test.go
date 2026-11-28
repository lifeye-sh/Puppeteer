package application

import (
	"bytes"
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"sync"
	"testing"
)

func preflightCheck(t *testing.T, report map[string]any, code string) string {
	t.Helper()
	for _, item := range report["evidence"].(map[string]any)["checks"].([]any) {
		row := item.(map[string]any)
		if row["code"] == code {
			return row["status"].(string)
		}
	}
	t.Fatalf("missing check %s", code)
	return ""
}
func TestProjectPreflightEvidenceRetentionAndRollback(t *testing.T) {
	pool, app, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	ctx := context.Background()
	f := planFixture(t, srv, owner, "preflight-evidence")
	base := "/api/projects/" + f.Project
	r := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	id := plan["id"].(string)
	path := base + "/plans/" + id + "/preflight"
	input := projectrelease.PreflightInput{SnapshotSHA256: plan["snapshotSha256"].(string)}
	run := func() map[string]any {
		r := call(t, srv.URL, "POST", path, input, owner, origin)
		expect(t, r, 200)
		if strings.Contains(string(r.body), "PLAN_SECRET_MUST_NEVER_LEAK") || strings.Contains(string(r.body), "sealed") {
			t.Fatal("secret leak")
		}
		return object(t, r)
	}
	expect(t, call(t, srv.URL, "POST", path, projectrelease.PreflightInput{SnapshotSHA256: strings.Repeat("0", 64)}, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"snapshotSha256": input.SnapshotSHA256, "ready": true}, owner, origin), 400)
	expect(t, call(t, srv.URL, "POST", path, input, owner, "https://foreign.invalid"), 403)
	first := run()
	if first["ready"] != false || first["checkedByMe"] != true || first["expired"] != false || first["contextChanged"] != false {
		t.Fatal(first)
	}
	if first["evidence"].(map[string]any)["scope"] != "control-plane-v1" {
		t.Fatal(first)
	}
	for _, code := range []string{"snapshot", "configuration", "version-binding", "runtime-definition", "variables", "secret-versions", "artifact-content"} {
		if preflightCheck(t, first, code) != "passed" {
			t.Fatal(code, first)
		}
	}
	if preflightCheck(t, first, "artifact-platform") != "unknown" || preflightCheck(t, first, "approval") != "unknown" || preflightCheck(t, first, "executor") != "unknown" {
		t.Fatal(first)
	}
	before := memberVersion(t, srv, owner, f.Project)
	run()
	if memberVersion(t, srv, owner, f.Project) != before {
		t.Fatal("diagnostic changed project definition version")
	}
	// The same raw byte count cannot hide corruption. Verification uses original bytes.
	var original []byte
	if e := pool.QueryRow(ctx, `SELECT payload FROM release_artifact_chunks WHERE artifact_id=$1`, f.Artifact).Scan(&original); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, `UPDATE release_artifact_chunks SET payload=set_byte(payload,0,get_byte(payload,0)#1) WHERE artifact_id=$1`, f.Artifact); e != nil {
		t.Fatal(e)
	}
	if got := run(); preflightCheck(t, got, "artifact-content") != "blocked" || preflightCheck(t, got, "artifact-platform") != "unknown" {
		t.Fatal(got)
	}
	if _, e := pool.Exec(ctx, `UPDATE release_artifact_chunks SET payload=$2 WHERE artifact_id=$1`, f.Artifact, original); e != nil {
		t.Fatal(e)
	}
	key := app.config.VaultKey
	app.config.VaultKey = bytes.Repeat([]byte{1}, 32)
	badKey := run()
	app.config.VaultKey = key
	if preflightCheck(t, badKey, "secret-versions") != "blocked" {
		t.Fatal(badKey)
	}
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+f.Environment+"/variables", map[string]any{"version": 2, "items": []any{map[string]any{"name": "PORT", "value": "9090"}}}, owner, origin), 204)
	if got := run(); preflightCheck(t, got, "configuration") != "blocked" || preflightCheck(t, got, "secret-versions") != "passed" {
		t.Fatal(got)
	}
	if _, e := pool.Exec(ctx, `UPDATE release_preflight_reports SET checked_at=now()-interval '10 minutes',expires_at=now()-interval '5 minutes' WHERE id=$1`, first["id"]); e != nil {
		t.Fatal(e)
	}
	history := readTargets(t, srv, owner, path)
	found := false
	for _, item := range history["items"].([]any) {
		report := item.(map[string]any)
		if report["id"] == first["id"] {
			found = true
			if report["expired"] != true || report["contextChanged"] != true {
				t.Fatal(report)
			}
		}
	}
	if !found {
		t.Fatal("history missing")
	}
	for range 8 {
		run()
	}
	history = readTargets(t, srv, owner, path)
	if len(history["items"].([]any)) != 10 {
		t.Fatal("unbounded history")
	}
	var idsBefore string
	if e := pool.QueryRow(ctx, `SELECT string_agg(id::text,',' ORDER BY id) FROM release_preflight_reports WHERE plan_id=$1`, id).Scan(&idsBefore); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_preflight_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.plans.preflighted' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_preflight_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_preflight_audit();`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 503)
	var idsAfter string
	if e := pool.QueryRow(ctx, `SELECT string_agg(id::text,',' ORDER BY id) FROM release_preflight_reports WHERE plan_id=$1`, id).Scan(&idsAfter); e != nil || idsBefore != idsAfter {
		t.Fatal("retention pruning was not rolled back", e)
	}
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_preflight_audit ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- call(t, srv.URL, "POST", path, input, owner, origin).status }()
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != 200 {
			t.Fatal(code)
		}
	}
	if len(readTargets(t, srv, owner, path)["items"].([]any)) != 10 {
		t.Fatal("concurrent retention overflow")
	}
	if _, e := pool.Exec(ctx, `UPDATE release_plans SET snapshot=jsonb_set(snapshot,'{unit,name}','"tampered"') WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": true, "version": memberVersion(t, srv, owner, f.Project)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	if readTargets(t, srv, owner, path)["canRun"] != false {
		t.Fatal("archived report writable")
	}
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": false, "version": memberVersion(t, srv, owner, f.Project)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "DELETE", base+"/plans/"+id, nil, owner, origin), 204)
	var count int
	if e := pool.QueryRow(ctx, `SELECT count(*) FROM release_preflight_reports WHERE plan_id=$1`, id).Scan(&count); e != nil || count != 0 {
		t.Fatal("report orphan", count, e)
	}
}

func TestProjectPreflightCurrentPermissionsAndCheckerScope(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "preflight-scope")
	base := "/api/projects/" + f.Project
	result := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, result, 200)
	plan := object(t, result)
	id := plan["id"].(string)
	path := base + "/plans/" + id + "/preflight"
	input := projectrelease.PreflightInput{SnapshotSHA256: plan["snapshotSha256"].(string)}
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "preflight members", "permissions": []string{"project.manage"}}, owner)
	editorID := postID(t, srv, "/api/admin/users", userInput("preflight-editor", []string{role}, nil), owner)
	for _, name := range []string{"preflight-viewer", "preflight-outsider"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	editor, viewer, outside := loginAs(t, srv, "preflight-editor"), loginAs(t, srv, "preflight-viewer"), loginAs(t, srv, "preflight-outsider")
	addProjectMember(t, srv, owner, f.Project, "preflight-editor", "maintainer")
	addProjectMember(t, srv, owner, f.Project, "preflight-viewer", "viewer")
	expect(t, call(t, srv.URL, "POST", path, input, viewer, origin), 403)
	expect(t, call(t, srv.URL, "GET", path, nil, outside, origin), 404)
	expect(t, call(t, srv.URL, "POST", path, input, outside, origin), 404)
	// A maintainer without asset access may record a blocked diagnostic, never use
	// another member's permission. Both newly generated and historical views redact.
	r := call(t, srv.URL, "POST", path, input, editor, origin)
	expect(t, r, 200)
	if object(t, r)["redacted"] != true || object(t, r)["ready"] != false || strings.Contains(string(r.body), f.Asset) {
		t.Fatal("inaccessible target leak")
	}
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"userId": editorID, "resourceId": f.Asset}, owner)
	r = call(t, srv.URL, "POST", path, input, editor, origin)
	expect(t, r, 200)
	if object(t, r)["redacted"] != false || object(t, r)["checkedByMe"] != true {
		t.Fatal(object(t, r))
	}
	if readTargets(t, srv, owner, path)["items"].([]any)[0].(map[string]any)["checkedByMe"] != false {
		t.Fatal("transferred creator identity")
	}
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, owner, origin), 204)
	for _, cookie := range []*http.Cookie{editor, viewer} {
		r = call(t, srv.URL, "GET", path, nil, cookie, origin)
		expect(t, r, 200)
		if strings.Contains(string(r.body), f.Asset) || strings.Contains(string(r.body), "PLAN_PRIVATE_TARGET") || strings.Contains(string(r.body), "192.0.2.10") {
			t.Fatal("history leaked target", string(r.body))
		}
		for _, item := range object(t, r)["items"].([]any) {
			report := item.(map[string]any)
			if report["redacted"] != true {
				t.Fatal(report)
			}
			checks := report["evidence"].(map[string]any)["targets"].([]any)[0].(map[string]any)["checks"].([]any)
			if len(checks) != 1 || checks[0].(map[string]any)["code"] != "current-access" {
				t.Fatal("historical authorization exposed")
			}
		}
	}
	p2, _ := targetFixture(t, srv, owner, "preflight-other")
	wrong := "/api/projects/" + p2 + "/plans/" + id + "/preflight"
	expect(t, call(t, srv.URL, "GET", wrong, nil, owner, origin), 404)
	expect(t, call(t, srv.URL, "POST", wrong, input, owner, origin), 404)
}
