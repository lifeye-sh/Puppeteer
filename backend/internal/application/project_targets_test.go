package application

import (
	"context"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/modules/authorization"
	"strings"
	"sync"
	"testing"
)

func targetFixture(t *testing.T, srv *httptest.Server, cookie *http.Cookie, slug string) (string, string) {
	t.Helper()
	p := postID(t, srv, "/api/projects", map[string]any{"slug": slug, "name": slug}, cookie)
	base := "/api/projects/" + p
	c := postID(t, srv, base+"/components", componentInput(), cookie)
	e := postID(t, srv, base+"/environments", environmentInput(), cookie)
	return p, postID(t, srv, base+"/units", unitInput(c, e), cookie)
}
func readTargets(t *testing.T, srv *httptest.Server, cookie *http.Cookie, path string) map[string]any {
	t.Helper()
	r := call(t, srv.URL, "GET", path, nil, cookie, origin)
	expect(t, r, 200)
	return object(t, r)
}
func TestProjectTargetsScopeRevocationAndPolicy(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "target owner", "permissions": []string{"project.manage"}}, admin)
	uid := postID(t, srv, "/api/admin/users", userInput("target-owner", []string{role}, nil), admin)
	postID(t, srv, "/api/admin/users", userInput("target-other", []string{role}, nil), admin)
	owner, other := loginAs(t, srv, "target-owner"), loginAs(t, srv, "target-other")
	p, u := targetFixture(t, srv, owner, "targets")
	path := "/api/projects/" + p + "/units/" + u + "/targets"
	candidates := "/api/projects/" + p + "/target-assets"
	cred := postID(t, srv, "/api/admin/credentials", credInput("target secret"), admin)
	asset := postID(t, srv, "/api/admin/assets", assetInput("TARGET_PRIVATE_NAME", cred, ""), admin)
	hidden := postID(t, srv, "/api/admin/assets", assetInput("HIDDEN_NAME", cred, ""), admin)
	countAssets(t, srv, owner, candidates, 0)
	for _, c := range []*http.Cookie{other, admin} {
		expect(t, call(t, srv.URL, "GET", path, nil, c, origin), 404)
		expect(t, call(t, srv.URL, "GET", candidates, nil, c, origin), 404)
	}
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"assetId": asset, "version": 1}, owner, origin), 403)
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"userId": uid, "resourceId": asset}, admin)
	countAssets(t, srv, owner, candidates+"?pageSize=1", 1)
	candidateResult := call(t, srv.URL, "GET", candidates, nil, owner, origin)
	for _, secret := range []string{cred, "credentialId", "HIDDEN_NAME", "remote-only-secret"} {
		if strings.Contains(string(candidateResult.body), secret) {
			t.Fatal("candidate leak", secret)
		}
	}
	id := postID(t, srv, path, map[string]any{"assetId": asset, "version": 1}, owner)
	report := readTargets(t, srv, owner, path)
	if report["unitVersion"].(float64) != 2 || report["ready"] != false || report["scope"] != "inventory-only" {
		t.Fatal(report)
	}
	row := report["items"].([]any)[0].(map[string]any)
	if row["asset"].(map[string]any)["id"] != asset || row["ready"] != false {
		t.Fatal(row)
	}
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"assetId": asset, "version": 1}, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"assetId": asset, "version": 2}, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"assetId": hidden, "version": 2}, owner, origin), 403)
	p2, u2 := targetFixture(t, srv, owner, "other-project")
	wrong := "/api/projects/" + p2 + "/units/" + u + "/targets"
	expect(t, call(t, srv.URL, "GET", wrong, nil, owner, origin), 404)
	expect(t, call(t, srv.URL, "POST", wrong, map[string]any{"assetId": asset, "version": 2}, owner, origin), 404)
	expect(t, call(t, srv.URL, "DELETE", "/api/projects/"+p2+"/units/"+u2+"/targets/"+id+"?version=1", nil, owner, origin), 404)
	// A live policy change masks asset metadata without deleting the association.
	policy := authorization.PolicyDocument{Name: "deny target connect", Enabled: true, UserIDs: []string{uid}, Actions: map[string]bool{"connect": false}, Timezone: "UTC", Mode: "blacklist"}
	pid := postID(t, srv, "/api/admin/policies/strategy", policy, admin)
	masked := call(t, srv.URL, "GET", path, nil, owner, origin)
	expect(t, masked, 200)
	if strings.Contains(string(masked.body), asset) || strings.Contains(string(masked.body), "TARGET_PRIVATE_NAME") || strings.Contains(string(masked.body), "192.0.2.10") {
		t.Fatal("policy metadata leak", string(masked.body))
	}
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+p2+"/units/"+u2+"/targets", map[string]any{"assetId": asset, "version": 1}, owner, origin), 403)
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/policies/strategy/"+pid+"?version=1", nil, admin, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, admin, origin), 204)
	countAssets(t, srv, owner, candidates, 0)
	masked = call(t, srv.URL, "GET", path, nil, owner, origin)
	expect(t, masked, 200)
	if strings.Contains(string(masked.body), asset) || strings.Contains(string(masked.body), "TARGET_PRIVATE_NAME") {
		t.Fatal("revoked metadata leak")
	}
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id+"?version=1", nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id+"?version=2", nil, owner, origin), 204)
	if got := readTargets(t, srv, owner, path); len(got["items"].([]any)) != 0 || got["unitVersion"].(float64) != 3 {
		t.Fatal(got)
	}
	var leaks int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM operation_logs WHERE action LIKE 'project.targets.%' AND (details::text LIKE '%TARGET_PRIVATE_NAME%' OR details::text LIKE '%192.0.2.10%')`).Scan(&leaks); err != nil || leaks != 0 {
		t.Fatal(leaks, err)
	}
	expect(t, call(t, srv.URL, "GET", path, nil, nil, origin), 401)
}

func TestProjectTargetsConcurrencyArchiveAndDisabledAsset(t *testing.T) {
	_, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	p, u := targetFixture(t, srv, admin, "target-race")
	base := "/api/projects/" + p
	path := base + "/units/" + u + "/targets"
	cred := postID(t, srv, "/api/admin/credentials", credInput("race target secret"), admin)
	asset := postID(t, srv, "/api/admin/assets", assetInput("race asset", cred, ""), admin)
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses <- call(t, srv.URL, "POST", path, map[string]any{"assetId": asset, "version": 1}, admin, origin).status
		}()
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for s := range statuses {
		counts[s]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatal(counts)
	}
	report := readTargets(t, srv, admin, path)
	id := report["items"].([]any)[0].(map[string]any)["id"].(string)
	disabled := assetInput("race asset", cred, "")
	disabled["enabled"] = false
	disabled["version"] = 1
	expect(t, call(t, srv.URL, "PUT", "/api/admin/assets/"+asset, disabled, admin, origin), 200)
	report = readTargets(t, srv, admin, path)
	if _, ok := report["items"].([]any)[0].(map[string]any)["asset"]; ok {
		t.Fatal("disabled asset exposed", report)
	}
	cfg := configProject(t, srv.URL, admin, p)
	v := cfg["project"].(map[string]any)["version"]
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"version": v, "archived": true}, admin, origin), 200)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id+"?version=2", nil, admin, origin), 409)
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"assetId": asset, "version": 2}, admin, origin), 409)
	if !readTargets(t, srv, admin, path)["archived"].(bool) {
		t.Fatal("archive missing")
	}
}

func TestProjectTargetsAuditRollback(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	p, u := targetFixture(t, srv, admin, "target-audit")
	path := "/api/projects/" + p + "/units/" + u + "/targets"
	cred := postID(t, srv, "/api/admin/credentials", credInput("audit target secret"), admin)
	asset := postID(t, srv, "/api/admin/assets", assetInput("audit asset", cred, ""), admin)
	before := configProject(t, srv.URL, admin, p)
	_, err := pool.Exec(context.Background(), `CREATE FUNCTION reject_target_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.targets.%' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_target_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_target_audit();`)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"assetId": asset, "version": 1}, admin, origin), 503)
	after := configProject(t, srv.URL, admin, p)
	if before["project"].(map[string]any)["version"] != after["project"].(map[string]any)["version"] {
		t.Fatal("parent version not rolled back")
	}
	r := readTargets(t, srv, admin, path)
	if len(r["items"].([]any)) != 0 || r["unitVersion"].(float64) != 1 {
		t.Fatal("association not rolled back", r)
	}
	if _, err = pool.Exec(context.Background(), `ALTER TABLE operation_logs DISABLE TRIGGER reject_target_audit`); err != nil {
		t.Fatal(err)
	}
	id := postID(t, srv, path, map[string]any{"assetId": asset, "version": 1}, admin)
	if _, err = pool.Exec(context.Background(), `ALTER TABLE operation_logs ENABLE TRIGGER reject_target_audit`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id+"?version=2", nil, admin, origin), 503)
	r = readTargets(t, srv, admin, path)
	if len(r["items"].([]any)) != 1 || r["unitVersion"].(float64) != 2 {
		t.Fatal("unbind did not roll back", r)
	}
}

func TestProjectTargetsGroupGrantExpiryAndAssetDeletion(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "group target owner", "permissions": []string{"project.manage"}}, admin)
	dept := postID(t, srv, "/api/admin/departments", map[string]any{"name": "target department"}, admin)
	postID(t, srv, "/api/admin/users", userInput("group-target-owner", []string{role}, []string{dept}), admin)
	owner := loginAs(t, srv, "group-target-owner")
	p, u := targetFixture(t, srv, owner, "group-targets")
	path := "/api/projects/" + p + "/units/" + u + "/targets"
	parent := postID(t, srv, "/api/admin/resource-groups", map[string]any{"name": "target parent"}, admin)
	child := postID(t, srv, "/api/admin/resource-groups", map[string]any{"name": "target child", "parentId": parent}, admin)
	cred := postID(t, srv, "/api/admin/credentials", credInput("group target secret"), admin)
	asset := postID(t, srv, "/api/admin/assets", assetInput("group asset", cred, child), admin)
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"departmentId": dept, "resourceId": parent}, admin)
	postID(t, srv, path, map[string]any{"assetId": asset, "version": 1}, owner)
	if _, err := pool.Exec(context.Background(), `UPDATE grants SET valid_from=now()-interval '2 hours',expires_at=now()-interval '1 hour' WHERE id=$1`, grant); err != nil {
		t.Fatal(err)
	}
	r := readTargets(t, srv, owner, path)
	if _, ok := r["items"].([]any)[0].(map[string]any)["asset"]; ok {
		t.Fatal("expired grant exposed asset")
	}
	if _, err := pool.Exec(context.Background(), `UPDATE grants SET expires_at=NULL WHERE id=$1`, grant); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/assets/"+asset, nil, admin, origin), 204)
	r = readTargets(t, srv, owner, path)
	if _, ok := r["items"].([]any)[0].(map[string]any)["asset"]; ok {
		t.Fatal("deleted asset exposed")
	}
	expect(t, call(t, srv.URL, "DELETE", "/api/projects/"+p+"/units/"+u+"?version=2", nil, owner, origin), 204)
	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM release_unit_targets WHERE unit_id=$1`, u).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
