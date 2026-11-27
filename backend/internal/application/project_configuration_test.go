package application

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func configProject(t *testing.T, srvURL string, cookie *http.Cookie, id string) map[string]any {
	t.Helper()
	r := call(t, srvURL, "GET", "/api/projects/"+id+"/configuration", nil, cookie, origin)
	expect(t, r, 200)
	return object(t, r)
}
func componentInput() map[string]any {
	return map[string]any{"slug": "api", "name": "API", "description": "CONFIG_PRIVATE_MARKER", "kind": "web", "runtime": "go"}
}
func environmentInput() map[string]any {
	return map[string]any{"slug": "test", "name": "测试", "tier": "test"}
}
func unitInput(component, environment string) map[string]any {
	return map[string]any{"slug": "api-test", "name": "测试部署", "componentId": component, "environmentId": environment, "targetOS": "linux", "targetArch": "amd64", "mode": "systemd"}
}

func TestProjectConfigurationIsolationReferencesAndVersions(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "config-owner", "permissions": []string{"project.manage"}}, admin)
	postID(t, srv, "/api/admin/users", userInput("config-alice", []string{role}, nil), admin)
	postID(t, srv, "/api/admin/users", userInput("config-bob", []string{role}, nil), admin)
	alice, bob := loginAs(t, srv, "config-alice"), loginAs(t, srv, "config-bob")
	project := postID(t, srv, "/api/projects", map[string]any{"slug": "orders", "name": "订单"}, alice)
	other := postID(t, srv, "/api/projects", map[string]any{"slug": "other", "name": "其他"}, alice)
	base := "/api/projects/" + project
	otherBase := "/api/projects/" + other
	for _, cookie := range []*http.Cookie{bob, admin} {
		expect(t, call(t, srv.URL, "GET", base+"/configuration", nil, cookie, origin), 404)
	}
	expect(t, call(t, srv.URL, "POST", base+"/components", componentInput(), bob, origin), 404)
	component := postID(t, srv, base+"/components", componentInput(), alice)
	environment := postID(t, srv, base+"/environments", environmentInput(), alice)
	otherComponent := postID(t, srv, otherBase+"/components", componentInput(), alice)
	otherEnvironment := postID(t, srv, otherBase+"/environments", environmentInput(), alice)
	expect(t, call(t, srv.URL, "POST", base+"/components", componentInput(), alice, origin), 409)
	expect(t, call(t, srv.URL, "POST", base+"/units", unitInput(otherComponent, environment), alice, origin), 404)
	expect(t, call(t, srv.URL, "POST", base+"/units", unitInput(component, otherEnvironment), alice, origin), 404)
	bad := unitInput(component, environment)
	bad["targetOS"] = "windows"
	expect(t, call(t, srv.URL, "POST", base+"/units", bad, alice, origin), 422)
	unit := postID(t, srv, base+"/units", unitInput(component, environment), alice)
	before := configProject(t, srv.URL, alice, project)
	if len(before["components"].([]any)) != 1 || len(before["environments"].([]any)) != 1 || len(before["units"].([]any)) != 1 {
		t.Fatal(before)
	}
	// Referential integrity also holds against a direct SQL writer.
	_, err := pool.Exec(context.Background(), `INSERT INTO release_units(project_id,slug,name,component_id,environment_id,target_os,target_arch,mode) VALUES($1,'cross-project','cross',$2,$3,'linux','amd64','systemd')`, project, otherComponent, environment)
	if err == nil {
		t.Fatal("cross-project foreign key accepted")
	}
	for _, path := range []string{base + "/components/" + component, base + "/environments/" + environment} {
		expect(t, call(t, srv.URL, "DELETE", path+"?version=1", nil, alice, origin), 409)
	}
	changed := componentInput()
	changed["version"] = 1
	changed["kind"] = "desktop"
	expect(t, call(t, srv.URL, "PUT", base+"/components/"+component, changed, alice, origin), 409)
	// Every failed mutation must roll back the project revision as well as child state.
	after := configProject(t, srv.URL, alice, project)
	if before["project"].(map[string]any)["version"] != after["project"].(map[string]any)["version"] {
		t.Fatal("failed change touched project")
	}
	changed["kind"] = "web"
	changed["name"] = "API updated"
	expect(t, call(t, srv.URL, "PUT", otherBase+"/components/"+component, changed, alice, origin), 404)
	expect(t, call(t, srv.URL, "PUT", base+"/components/"+component, changed, alice, origin), 200)
	expect(t, call(t, srv.URL, "PUT", base+"/components/"+component, changed, alice, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+unit+"?version=1", nil, bob, origin), 404)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+unit+"?version=2", nil, alice, origin), 409)
	cfg := configProject(t, srv.URL, alice, project)
	version := cfg["project"].(map[string]any)["version"]
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"version": version, "archived": true}, alice, origin), 200)
	expect(t, call(t, srv.URL, "POST", base+"/environments", map[string]any{"slug": "prod", "name": "生产", "tier": "production"}, alice, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+unit+"?version=1", nil, alice, origin), 409)
	cfg = configProject(t, srv.URL, alice, project)
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"version": cfg["project"].(map[string]any)["version"], "archived": false}, alice, origin), 200)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+unit+"?version=1", nil, alice, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/components/"+component+"?version=2", nil, alice, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/environments/"+environment+"?version=1", nil, alice, origin), 204)
	final := configProject(t, srv.URL, alice, project)
	if len(final["components"].([]any))+len(final["environments"].([]any))+len(final["units"].([]any)) != 0 {
		t.Fatal(final)
	}
	var leaks int
	if e := pool.QueryRow(context.Background(), `SELECT count(*) FROM operation_logs WHERE action LIKE 'project.%' AND details::text LIKE '%CONFIG_PRIVATE_MARKER%'`).Scan(&leaks); e != nil || leaks != 0 {
		t.Fatal(leaks, e)
	}
	for _, path := range []string{"/api/projects/catalog", base + "/configuration"} {
		expect(t, call(t, srv.URL, "GET", path, nil, nil, origin), 401)
	}
	catalog := call(t, srv.URL, "GET", "/api/projects/catalog", nil, alice, origin)
	expect(t, catalog, 200)
	if !strings.Contains(string(catalog.body), `"executionAvailable":false`) {
		t.Fatal("advertised execution", string(catalog.body))
	}
}

func TestProjectConfigurationArchiveRace(t *testing.T) {
	_, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	id := postID(t, srv, "/api/projects", map[string]any{"slug": "race", "name": "race"}, admin)
	base := "/api/projects/" + id
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		statuses <- call(t, srv.URL, "POST", base+"/archive", map[string]any{"version": 1, "archived": true}, admin, origin).status
	}()
	go func() {
		defer wg.Done()
		statuses <- call(t, srv.URL, "POST", base+"/components", componentInput(), admin, origin).status
	}()
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for status := range statuses {
		counts[status]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatal("archive race admitted both writes", counts)
	}
	cfg := configProject(t, srv.URL, admin, id)
	archived := cfg["project"].(map[string]any)["archived"].(bool)
	if archived && len(cfg["components"].([]any)) != 0 {
		t.Fatal("created component after archive")
	}
}

func TestProjectConfigurationUpdatesAndAuditRollback(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	id := postID(t, srv, "/api/projects", map[string]any{"slug": "updates", "name": "更新测试"}, admin)
	base := "/api/projects/" + id
	component := postID(t, srv, base+"/components", componentInput(), admin)
	environment := postID(t, srv, base+"/environments", environmentInput(), admin)
	unit := postID(t, srv, base+"/units", unitInput(component, environment), admin)
	env := environmentInput()
	env["version"] = 1
	env["tier"] = "production"
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+environment, env, admin, origin), 200)
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+environment, env, admin, origin), 409)
	input := unitInput(component, environment)
	input["version"] = 1
	input["targetOS"] = "windows"
	input["mode"] = "windows-service"
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+unit, input, admin, origin), 200)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+unit, input, admin, origin), 409)
	cfg := configProject(t, srv.URL, admin, id)
	saved := cfg["units"].([]any)[0].(map[string]any)
	if saved["targetOS"] != "windows" || saved["mode"] != "windows-service" || saved["version"].(float64) != 2 {
		t.Fatal(saved)
	}
	// Reject audit insertion after the child and project have already been updated.
	_, err := pool.Exec(context.Background(), `CREATE FUNCTION reject_project_config_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.environments.updated' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_project_config_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_project_config_audit();`)
	if err != nil {
		t.Fatal(err)
	}
	env["version"] = 2
	env["tier"] = "test"
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+environment, env, admin, origin), 503)
	after := configProject(t, srv.URL, admin, id)
	if after["project"].(map[string]any)["version"] != cfg["project"].(map[string]any)["version"] {
		t.Fatal("audit failure did not roll back project")
	}
	restored := after["environments"].([]any)[0].(map[string]any)
	if restored["tier"] != "production" || restored["version"].(float64) != 2 {
		t.Fatal("audit failure did not roll back environment", restored)
	}
}
