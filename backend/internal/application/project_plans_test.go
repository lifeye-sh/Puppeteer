package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"sync"
	"testing"
)

type planFixtureData struct {
	Project, Unit, Environment, Secret, Asset, Binding, Artifact string
	Input                                                        projectrelease.ReleasePlanInput
}

func planFixture(t *testing.T, srv *httptest.Server, owner *http.Cookie, slug string) planFixtureData {
	t.Helper()
	p, u := targetFixture(t, srv, owner, slug)
	base := "/api/projects/" + p
	cfg := configProject(t, srv.URL, owner, p)
	unit := cfg["units"].([]any)[0].(map[string]any)
	c := unit["componentId"].(string)
	env := unit["environmentId"].(string)
	data := projectZIP(t, "app")
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: c, Version: "1.0.0", TargetOS: "linux", TargetArch: "amd64", SHA256: digest}, data)
	expect(t, r, 200)
	aid := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: aid, SHA256: digest, Version: 1}, owner, origin), 204)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 2, Config: processDefinition("linux")}, owner, origin), 204)
	cred := postID(t, srv, "/api/admin/credentials", credInput(slug), owner)
	asset := postID(t, srv, "/api/admin/assets", assetInput("PLAN_PRIVATE_TARGET_"+slug, cred, ""), owner)
	binding := postID(t, srv, base+"/units/"+u+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	secret := postID(t, srv, base+"/secrets", map[string]any{"name": "TOKEN", "value": "PLAN_SECRET_MUST_NEVER_LEAK"}, owner)
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+env+"/variables", map[string]any{"version": 1, "items": []any{map[string]any{"name": "PORT", "value": "8080"}, map[string]any{"name": "TOKEN", "secretId": secret, "secretVersion": 1}}}, owner, origin), 204)
	r = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: aid, SHA256: digest}}}, owner, origin)
	expect(t, r, 200)
	v := object(t, r)
	return planFixtureData{Project: p, Unit: u, Environment: env, Secret: secret, Asset: asset, Binding: binding, Artifact: aid, Input: projectrelease.ReleasePlanInput{Name: "test-plan", UnitID: u, ReleaseVersionID: v["id"].(string), ManifestSHA256: v["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 2}}
}
func TestProjectPlansSnapshotAndProtection(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "plan-snapshot")
	base := "/api/projects/" + f.Project
	path := base + "/plans"
	ctx := context.Background()
	stale := f.Input
	stale.EnvironmentVersion = 1
	expect(t, call(t, srv.URL, "POST", path, stale, owner, origin), 409)
	stale = f.Input
	stale.UnitVersion = 3
	expect(t, call(t, srv.URL, "POST", path, stale, owner, origin), 409)
	stale = f.Input
	stale.ComponentVersion = 2
	expect(t, call(t, srv.URL, "POST", path, stale, owner, origin), 409)
	stale = f.Input
	stale.ManifestSHA256 = strings.Repeat("0", 64)
	expect(t, call(t, srv.URL, "POST", path, stale, owner, origin), 409)
	r := call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	id := plan["id"].(string)
	digest := plan["snapshotSha256"]
	if plan["configurationChanged"] != false || plan["ready"] != false || plan["targetCount"] != float64(1) {
		t.Fatal(plan)
	}
	if strings.Contains(string(r.body), "PLAN_SECRET_MUST_NEVER_LEAK") || strings.Contains(string(r.body), "sealed") {
		t.Fatal("secret leak")
	}
	snapshot := plan["snapshot"].(map[string]any)
	if snapshot["artifact"].(map[string]any)["artifactId"] != f.Artifact {
		t.Fatal(snapshot)
	}
	expect(t, call(t, srv.URL, "POST", path, f.Input, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/versions/"+f.Input.ReleaseVersionID, nil, owner, origin), 409)
	version := readTargets(t, srv, owner, base+"/versions/"+f.Input.ReleaseVersionID)
	if version["referenceCount"] != float64(1) {
		t.Fatal(version)
	}
	expect(t, call(t, srv.URL, "PUT", base+"/secrets/"+f.Secret, map[string]any{"version": 1, "value": "rotated-plan-secret"}, owner, origin), 200)
	got := readTargets(t, srv, owner, path+"/"+id)
	if got["configurationChanged"] != false || got["snapshotSha256"] != digest {
		t.Fatal("rotation changed fixed secret reference")
	}
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+f.Environment+"/variables", map[string]any{"version": 2, "items": []any{map[string]any{"name": "PORT", "value": "9090"}}}, owner, origin), 204)
	refs := readTargets(t, srv, owner, base+"/secrets/"+f.Secret+"/references")["items"].([]any)
	if len(refs) != 1 || refs[0].(map[string]any)["kind"] != "plan" || refs[0].(map[string]any)["label"] != f.Input.Name || refs[0].(map[string]any)["version"] != float64(1) {
		t.Fatal("missing frozen plan secret reference")
	}
	changed := processDefinition("linux")
	changed.Process.Arguments = []string{"new.js"}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+f.Unit+"/runtime", projectrelease.RuntimeInput{Version: 4, Config: changed}, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+f.Unit+"/targets/"+f.Binding+"?version=5", nil, owner, origin), 204)
	got = readTargets(t, srv, owner, path+"/"+id)
	if got["configurationChanged"] != true || got["snapshotSha256"] != digest {
		t.Fatal(got)
	}
	frozen := got["snapshot"].(map[string]any)
	if frozen["variables"].([]any)[0].(map[string]any)["value"] != "8080" || frozen["runtime"].(map[string]any)["process"].(map[string]any)["arguments"].([]any)[0] != "app.js" {
		t.Fatal("snapshot overwritten")
	}
	expect(t, call(t, srv.URL, "DELETE", base+"/secrets/"+f.Secret+"?version=2", nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+f.Unit+"?version=6", nil, owner, origin), 409)
	for _, q := range []string{`DELETE FROM assets WHERE id=$1`, `DELETE FROM resource_registry WHERE id=$1`} {
		if _, e := pool.Exec(ctx, q, f.Asset); e == nil {
			t.Fatal("plan lost asset", q)
		}
	}
	if _, e := pool.Exec(ctx, `DELETE FROM release_project_secret_versions WHERE secret_id=$1 AND version=1`, f.Secret); e == nil {
		t.Fatal("plan lost secret version")
	}
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_plan_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.plans.%' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_plan_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_plan_audit();`); e != nil {
		t.Fatal(e)
	}
	before := memberVersion(t, srv, owner, f.Project)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, owner, origin), 503)
	if memberVersion(t, srv, owner, f.Project) != before {
		t.Fatal("audit did not roll back")
	}
	expect(t, call(t, srv.URL, "GET", path+"/"+id, nil, owner, origin), 200)
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_plan_audit ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": true, "version": memberVersion(t, srv, owner, f.Project)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", path, f.Input, owner, origin), 409)
	expect(t, call(t, srv.URL, "GET", path+"/"+id, nil, owner, origin), 200)
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": false, "version": memberVersion(t, srv, owner, f.Project)}, owner, origin), 200)
	var raw, audit string
	if e := pool.QueryRow(ctx, `SELECT snapshot::text FROM release_plans WHERE id=$1`, id).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	if e := pool.QueryRow(ctx, `SELECT coalesce(string_agg(details::text,''),'') FROM operation_logs WHERE action LIKE 'project.plans.%'`).Scan(&audit); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(raw, "PLAN_SECRET_MUST_NEVER_LEAK") || strings.Contains(audit, "8080") || strings.Contains(audit, f.Asset) {
		t.Fatal("secret/config in snapshot or audit")
	}
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/versions/"+f.Input.ReleaseVersionID, nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/secrets/"+f.Secret+"?version=2", nil, owner, origin), 204)
	var count int
	if e := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM release_plan_targets)+(SELECT count(*) FROM release_plan_secret_refs)`).Scan(&count); e != nil || count != 0 {
		t.Fatal(count, e)
	}
	if _, e := pool.Exec(ctx, `DELETE FROM assets WHERE id=$1`, f.Asset); e != nil {
		t.Fatal(e)
	}
}

func TestProjectPlansPermissionsRollbackAndRace(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "plan-access")
	base := "/api/projects/" + f.Project
	path := base + "/plans"
	ctx := context.Background()
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "plan members", "permissions": []string{"project.manage"}}, owner)
	uid := postID(t, srv, "/api/admin/users", userInput("plan-editor", []string{role}, nil), owner)
	for _, name := range []string{"plan-viewer", "plan-outsider"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	editor, viewer, outside := loginAs(t, srv, "plan-editor"), loginAs(t, srv, "plan-viewer"), loginAs(t, srv, "plan-outsider")
	addProjectMember(t, srv, owner, f.Project, "plan-editor", "maintainer")
	addProjectMember(t, srv, owner, f.Project, "plan-viewer", "viewer")
	expect(t, call(t, srv.URL, "POST", path, f.Input, viewer, origin), 403)
	expect(t, call(t, srv.URL, "POST", path, f.Input, editor, origin), 403)
	expect(t, call(t, srv.URL, "GET", path, nil, outside, origin), 404)
	expect(t, call(t, srv.URL, "POST", path, f.Input, owner, "https://foreign.invalid"), 403)
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"userId": uid, "resourceId": f.Asset}, owner)
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_plan_create_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.plans.created' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_plan_create_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_plan_create_audit();`); e != nil {
		t.Fatal(e)
	}
	before := memberVersion(t, srv, owner, f.Project)
	expect(t, call(t, srv.URL, "POST", path, f.Input, editor, origin), 503)
	var count int
	if e := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM release_plans)+(SELECT count(*) FROM release_plan_targets)+(SELECT count(*) FROM release_plan_secret_refs)`).Scan(&count); e != nil || count != 0 || memberVersion(t, srv, owner, f.Project) != before {
		t.Fatal("partial commit", count, e)
	}
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_plan_create_audit ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	results := make(chan result, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); results <- call(t, srv.URL, "POST", path, f.Input, editor, origin) }()
	}
	wg.Wait()
	close(results)
	counts := map[int]int{}
	id := ""
	for r := range results {
		counts[r.status]++
		if r.status == 200 {
			id = object(t, r)["id"].(string)
		}
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatal(counts)
	}
	for _, cookie := range []*http.Cookie{viewer, editor} {
		if cookie == editor {
			expect(t, call(t, srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, owner, origin), 204)
		}
		r := call(t, srv.URL, "GET", path+"/"+id, nil, cookie, origin)
		expect(t, r, 200)
		if object(t, r)["snapshotRedacted"] != true || strings.Contains(string(r.body), f.Asset) || strings.Contains(string(r.body), "PLAN_PRIVATE_TARGET") || strings.Contains(string(r.body), "192.0.2.10") {
			t.Fatal("revoked target leak", string(r.body))
		}
	}
	expect(t, call(t, srv.URL, "GET", path+"/"+id, nil, outside, origin), 404)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, viewer, origin), 403)
	p2, _ := targetFixture(t, srv, owner, "plan-other")
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+p2+"/plans", f.Input, owner, origin), 404)
	expect(t, call(t, srv.URL, "GET", "/api/projects/"+p2+"/plans/"+id, nil, owner, origin), 404)
	// Tampering a persisted snapshot is detected before returning or redacting it.
	if _, e := pool.Exec(ctx, `UPDATE release_plans SET snapshot=jsonb_set(snapshot,'{unit,name}','"tampered"') WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", path+"/"+id, nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, editor, origin), 204)
	// Creation/deletion is serialized by the project lock: no dangling version.
	var created, deleted result
	wg.Add(2)
	go func() { defer wg.Done(); created = call(t, srv.URL, "POST", path, f.Input, owner, origin) }()
	go func() {
		defer wg.Done()
		deleted = call(t, srv.URL, "DELETE", base+"/versions/"+f.Input.ReleaseVersionID, nil, owner, origin)
	}()
	wg.Wait()
	if !((created.status == 200 && deleted.status == 409) || (created.status == 404 && deleted.status == 204)) {
		t.Fatal(created, deleted)
	}
}

func TestProjectPlansIncompleteAndCorruptContent(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "plan-invalid")
	base := "/api/projects/" + f.Project
	ctx := context.Background()
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+f.Unit+"/runtime?version=4", nil, owner, origin), 204)
	f.Input.UnitVersion = 5
	expect(t, call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin), 422)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+f.Unit+"/runtime", projectrelease.RuntimeInput{Version: 5, Config: processDefinition("linux")}, owner, origin), 204)
	f.Input.UnitVersion = 6
	if _, e := pool.Exec(ctx, `UPDATE release_artifact_chunks SET payload=set_byte(payload,0,get_byte(payload,0)#1) WHERE artifact_id=$1`, f.Artifact); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+f.Unit+"/targets/"+f.Binding+"?version=6", nil, owner, origin), 204)
	f.Input.UnitVersion = 7
	expect(t, call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin), 422)
}
