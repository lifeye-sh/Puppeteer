package application

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func memberVersion(t *testing.T, srv *httptest.Server, c *http.Cookie, p string) any {
	t.Helper()
	r := call(t, srv.URL, "GET", "/api/projects/"+p+"/members", nil, c, origin)
	expect(t, r, 200)
	return object(t, r)["version"]
}
func addProjectMember(t *testing.T, srv *httptest.Server, c *http.Cookie, p, name, role string) {
	t.Helper()
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+p+"/members", map[string]any{"username": name, "role": role, "version": memberVersion(t, srv, c, p)}, c, origin), 200)
}
func TestProjectMembersRolesAndAssetIntersection(t *testing.T) {
	_, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "project collaboration", "permissions": []string{"project.manage"}}, admin)
	ids := map[string]string{}
	cookies := map[string]*http.Cookie{}
	for _, name := range []string{"member-owner", "member-edit", "member-view", "member-outsider"} {
		ids[name] = postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), admin)
		cookies[name] = loginAs(t, srv, name)
	}
	owner, edit, view := cookies["member-owner"], cookies["member-edit"], cookies["member-view"]
	p, u := targetFixture(t, srv, owner, "collaboration")
	base := "/api/projects/" + p
	targets := base + "/units/" + u + "/targets"
	addProjectMember(t, srv, owner, p, "member-edit", "maintainer")
	addProjectMember(t, srv, owner, p, "member-view", "viewer")
	for _, entry := range []struct {
		cookie *http.Cookie
		role   string
	}{{owner, "owner"}, {edit, "maintainer"}, {view, "viewer"}} {
		cfg := configProject(t, srv.URL, entry.cookie, p)
		if cfg["project"].(map[string]any)["accessRole"] != entry.role {
			t.Fatal(cfg)
		}
		list := call(t, srv.URL, "GET", "/api/projects", nil, entry.cookie, origin)
		expect(t, list, 200)
		if object(t, list)["total"].(float64) != 1 {
			t.Fatal(string(list.body))
		}
	}
	for _, c := range []*http.Cookie{admin, cookies["member-outsider"]} {
		expect(t, call(t, srv.URL, "GET", base, nil, c, origin), 404)
		expect(t, call(t, srv.URL, "GET", base+"/members", nil, c, origin), 404)
	}
	v := memberVersion(t, srv, owner, p)
	for _, c := range []*http.Cookie{edit, view} {
		expect(t, call(t, srv.URL, "GET", base+"/members", nil, c, origin), 403)
		expect(t, call(t, srv.URL, "POST", base+"/members", map[string]any{"username": "member-outsider", "role": "maintainer", "version": v}, c, origin), 403)
		expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": true, "version": v}, c, origin), 403)
	}
	expect(t, call(t, srv.URL, "POST", base+"/components", map[string]any{"slug": "view-test", "name": "readonly", "kind": "web", "runtime": "go"}, view, origin), 403)
	expect(t, call(t, srv.URL, "PUT", base, map[string]any{"slug": "collaboration", "name": "readonly", "version": v}, view, origin), 403)
	expect(t, call(t, srv.URL, "PUT", base, map[string]any{"slug": "collaboration", "name": "maintained", "version": v}, edit, origin), 200)
	postID(t, srv, base+"/components", map[string]any{"slug": "new-api", "name": "new", "kind": "web", "runtime": "go"}, edit)
	cred := postID(t, srv, "/api/admin/credentials", credInput("member asset secret"), admin)
	asset := postID(t, srv, "/api/admin/assets", assetInput("OWNER_ASSET_PRIVATE", cred, ""), admin)
	postID(t, srv, "/api/admin/grants", map[string]any{"userId": ids["member-owner"], "resourceId": asset}, admin)
	target := postID(t, srv, targets, map[string]any{"assetId": asset, "version": 1}, owner)
	for _, c := range []*http.Cookie{edit, view} {
		countAssets(t, srv, c, base+"/target-assets", 0)
		report := call(t, srv.URL, "GET", targets, nil, c, origin)
		expect(t, report, 200)
		if strings.Contains(string(report.body), "OWNER_ASSET_PRIVATE") || strings.Contains(string(report.body), asset) {
			t.Fatal("inherited owner asset access")
		}
	}
	expect(t, call(t, srv.URL, "POST", targets, map[string]any{"assetId": asset, "version": 2}, edit, origin), 403)
	expect(t, call(t, srv.URL, "DELETE", targets+"/"+target+"?version=2", nil, view, origin), 403)
	if readTargets(t, srv, view, targets)["canEdit"] != false {
		t.Fatal("viewer advertised edit")
	}
	// Global permission remains necessary even after project membership is granted.
	postID(t, srv, "/api/admin/users", userInput("member-no-module", nil, nil), admin)
	addProjectMember(t, srv, owner, p, "member-no-module", "viewer")
	noModule := loginAs(t, srv, "member-no-module")
	expect(t, call(t, srv.URL, "GET", base, nil, noModule, origin), 403)
	v = memberVersion(t, srv, owner, p)
	expect(t, call(t, srv.URL, "PUT", base+"/members/"+ids["member-edit"], map[string]any{"role": "viewer", "version": v}, owner, origin), 200)
	expect(t, call(t, srv.URL, "PUT", base+"/members/"+ids["member-edit"], map[string]any{"role": "maintainer", "version": v}, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", targets+"/"+target+"?version=2", nil, edit, origin), 403)
	expect(t, call(t, srv.URL, "DELETE", base+"/members/"+ids["member-view"]+"?version="+fmt.Sprint(memberVersion(t, srv, owner, p)), nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "GET", base+"/configuration", nil, view, origin), 404)
	expect(t, call(t, srv.URL, "GET", targets, nil, view, origin), 404)
	list := call(t, srv.URL, "GET", "/api/projects", nil, view, origin)
	expect(t, list, 200)
	if object(t, list)["total"].(float64) != 0 {
		t.Fatal("removed member listed")
	}
}

func TestProjectMembersOwnerArchiveAndAudit(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "member audit", "permissions": []string{"project.manage"}}, admin)
	uid := postID(t, srv, "/api/admin/users", userInput("member-audit", []string{role}, nil), admin)
	p, _ := targetFixture(t, srv, admin, "members-audit")
	base := "/api/projects/" + p
	v := memberVersion(t, srv, admin, p)
	for _, name := range []string{"accept-admin", "missing-user"} {
		r := call(t, srv.URL, "POST", base+"/members", map[string]any{"username": name, "role": "viewer", "version": v}, admin, origin)
		if name == "accept-admin" {
			expect(t, r, 422)
		} else {
			expect(t, r, 404)
		}
	}
	expect(t, call(t, srv.URL, "POST", base+"/members", map[string]any{"username": "member-audit", "role": "owner", "version": v}, admin, origin), 422)
	addProjectMember(t, srv, admin, p, "member-audit", "viewer")
	expect(t, call(t, srv.URL, "POST", base+"/members", map[string]any{"username": "member-audit", "role": "viewer", "version": memberVersion(t, srv, admin, p)}, admin, origin), 409)
	// Audit insertion fails after the role change; both membership and parent revision roll back.
	_, err := pool.Exec(context.Background(), `CREATE FUNCTION reject_member_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.members.%' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_member_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_member_audit();`)
	if err != nil {
		t.Fatal(err)
	}
	v = memberVersion(t, srv, admin, p)
	expect(t, call(t, srv.URL, "PUT", base+"/members/"+uid, map[string]any{"role": "maintainer", "version": v}, admin, origin), 503)
	expect(t, call(t, srv.URL, "DELETE", base+"/members/"+uid+"?version="+fmt.Sprint(v), nil, admin, origin), 503)
	members := readTargets(t, srv, admin, base+"/members")
	if members["version"] != v || members["items"].([]any)[0].(map[string]any)["role"] != "viewer" {
		t.Fatal("member transaction not rolled back", members)
	}
	if _, err = pool.Exec(context.Background(), `DROP TRIGGER reject_member_audit ON operation_logs`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"version": v, "archived": true}, admin, origin), 200)
	v = memberVersion(t, srv, admin, p)
	expect(t, call(t, srv.URL, "PUT", base+"/members/"+uid, map[string]any{"role": "maintainer", "version": v}, admin, origin), 409)
	expect(t, call(t, srv.URL, "POST", base+"/members", map[string]any{"username": "member-audit", "role": "viewer", "version": v}, admin, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/members/"+uid+"?version="+fmt.Sprint(v), nil, admin, origin), 204)
}

func TestProjectMemberRevocationSerializesWithConfiguration(t *testing.T) {
	_, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "member race", "permissions": []string{"project.manage"}}, admin)
	uid := postID(t, srv, "/api/admin/users", userInput("member-race", []string{role}, nil), admin)
	member := loginAs(t, srv, "member-race")
	p, _ := targetFixture(t, srv, admin, "members-race")
	base := "/api/projects/" + p
	addProjectMember(t, srv, admin, p, "member-race", "maintainer")
	v := memberVersion(t, srv, admin, p)
	var wg sync.WaitGroup
	wg.Add(2)
	var removal, edit int
	go func() {
		defer wg.Done()
		removal = call(t, srv.URL, "DELETE", base+"/members/"+uid+"?version="+fmt.Sprint(v), nil, admin, origin).status
	}()
	go func() {
		defer wg.Done()
		edit = call(t, srv.URL, "POST", base+"/components", map[string]any{"slug": "racing", "name": "race", "kind": "web", "runtime": "go"}, member, origin).status
	}()
	wg.Wait()
	if !(removal == 204 && edit == 404 || removal == 409 && edit == 200) {
		t.Fatalf("inconsistent revocation order: removal=%d edit=%d", removal, edit)
	}
	if removal == 409 {
		expect(t, call(t, srv.URL, "DELETE", base+"/members/"+uid+"?version="+fmt.Sprint(memberVersion(t, srv, admin, p)), nil, admin, origin), 204)
	}
	expect(t, call(t, srv.URL, "POST", base+"/environments", environmentInput(), member, origin), 404)
}
