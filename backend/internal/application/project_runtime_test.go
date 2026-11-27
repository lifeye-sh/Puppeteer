package application

import (
	"context"
	"fmt"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"sync"
	"testing"
)

func processDefinition(os string) *projectrelease.RuntimeConfig {
	p := &projectrelease.ProcessConfig{Executable: "/usr/bin/node", WorkingDirectory: "/opt/订单 app", Arguments: []string{"app.js", "", "hello world", "$(literal)"}, StartTimeoutSeconds: 60, StopTimeoutSeconds: 30}
	if os == "windows" {
		p.Executable = `C:\Program Files\nodejs\node.exe`
		p.WorkingDirectory = `D:\应用\current`
	}
	return &projectrelease.RuntimeConfig{Process: p, Health: projectrelease.HealthConfig{Kind: "http", Port: 8080, Path: "/health", ExpectedStatus: 200, TimeoutSeconds: 5, IntervalSeconds: 10, Attempts: 6}}
}
func TestProjectRuntimeRolesVersionsAndChanges(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "runtime access", "permissions": []string{"project.manage"}}, owner)
	for _, name := range []string{"runtime-edit", "runtime-view", "runtime-outside"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	editor, viewer, outside := loginAs(t, srv, "runtime-edit"), loginAs(t, srv, "runtime-view"), loginAs(t, srv, "runtime-outside")
	p, u := targetFixture(t, srv, owner, "runtime-test")
	base := "/api/projects/" + p
	path := base + "/units/" + u + "/runtime"
	addProjectMember(t, srv, owner, p, "runtime-edit", "maintainer")
	addProjectMember(t, srv, owner, p, "runtime-view", "viewer")
	state := readTargets(t, srv, owner, path)
	if state["config"] != nil || state["canEdit"] != true {
		t.Fatal(state)
	}
	expect(t, call(t, srv.URL, "GET", path, nil, outside, origin), 404)
	input := projectrelease.RuntimeInput{Version: 1, Config: processDefinition("linux")}
	expect(t, call(t, srv.URL, "PUT", path, input, viewer, origin), 403)
	expect(t, call(t, srv.URL, "PUT", path, input, outside, origin), 404)
	expect(t, call(t, srv.URL, "PUT", path, input, editor, origin), 204)
	expect(t, call(t, srv.URL, "PUT", path, input, editor, origin), 409)
	state = readTargets(t, srv, viewer, path)
	if state["canEdit"] != false || state["unit"].(map[string]any)["version"] != float64(2) {
		t.Fatal(state)
	}
	args := state["config"].(map[string]any)["process"].(map[string]any)["arguments"].([]any)
	if len(args) != 4 || args[1] != "" || args[3] != "$(literal)" {
		t.Fatal("arguments altered", args)
	}
	cfg := configProject(t, srv.URL, owner, p)
	unit := cfg["units"].([]any)[0].(map[string]any)
	changed := unitInput(unit["componentId"].(string), unit["environmentId"].(string))
	changed["version"] = 2
	changed["mode"] = "windows-service"
	changed["targetOS"] = "windows"
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u, changed, owner, origin), 409)
	component := cfg["components"].([]any)[0].(map[string]any)
	comp := componentInput()
	comp["version"] = component["version"]
	comp["runtime"] = "python"
	expect(t, call(t, srv.URL, "PUT", base+"/components/"+component["id"].(string), comp, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"?version=2", nil, viewer, origin), 403)
	expect(t, call(t, srv.URL, "DELETE", path+"?version=1", nil, editor, origin), 409)
	// Audit failure must roll back both config and unit/project revisions.
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_runtime_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.runtime.%' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_runtime_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_runtime_audit();`); err != nil {
		t.Fatal(err)
	}
	before := memberVersion(t, srv, owner, p)
	expect(t, call(t, srv.URL, "DELETE", path+"?version=2", nil, owner, origin), 503)
	input.Version = 2
	input.Config.Process.Arguments = []string{"rollback-marker"}
	expect(t, call(t, srv.URL, "PUT", path, input, owner, origin), 503)
	if memberVersion(t, srv, owner, p) != before || readTargets(t, srv, owner, path)["unit"].(map[string]any)["version"] != float64(2) {
		t.Fatal("audit did not roll back")
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER reject_runtime_audit ON operation_logs`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "DELETE", path+"?version=2", nil, editor, origin), 204)
	changed["version"] = 3
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u, changed, owner, origin), 200)
	input.Version = 4
	input.Config = processDefinition("linux")
	expect(t, call(t, srv.URL, "PUT", path, input, owner, origin), 422)
	input.Config = processDefinition("windows")
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- call(t, srv.URL, "PUT", path, input, editor, origin).status }()
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for code := range codes {
		counts[code]++
	}
	if counts[204] != 1 || counts[409] != 1 {
		t.Fatal(counts)
	}
	var audit string
	if err := pool.QueryRow(ctx, `SELECT coalesce(string_agg(details::text,''),'') FROM operation_logs WHERE action LIKE 'project.runtime.%'`).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(audit, "Program Files") || strings.Contains(audit, "arguments") || strings.Contains(audit, "/health") {
		t.Fatal("audit copied configuration")
	}
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"version": memberVersion(t, srv, owner, p), "archived": true}, owner, origin), 200)
	input.Version = 5
	expect(t, call(t, srv.URL, "PUT", path, input, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"?version=5", nil, owner, origin), 409)
	if readTargets(t, srv, owner, path)["canEdit"] != false {
		t.Fatal("archived writable")
	}
}

func TestProjectRuntimeModesAndStrictInput(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, u := targetFixture(t, srv, owner, "runtime-mode")
	base := "/api/projects/" + p
	path := base + "/units/" + u + "/runtime"
	for _, body := range []any{map[string]any{"version": 1}, map[string]any{"version": 1, "config": nil}} {
		expect(t, call(t, srv.URL, "PUT", path, body, owner, origin), 422)
	}
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 1, "config": map[string]any{"health": map[string]any{"kind": "none", "url": "https://example.invalid"}}}, owner, origin), 400)
	other, _ := targetFixture(t, srv, owner, "runtime-other")
	expect(t, call(t, srv.URL, "GET", "/api/projects/"+other+"/units/"+u+"/runtime", nil, owner, origin), 404)
	config := processDefinition("linux")
	config.Process.Arguments = make([]string, 32)
	for i := range config.Process.Arguments {
		config.Process.Arguments[i] = strings.Repeat("<", 2048)
	}
	expect(t, call(t, srv.URL, "PUT", path, projectrelease.RuntimeInput{Version: 1, Config: config}, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", path+"?version=2", nil, owner, origin), 204)
	cfg := configProject(t, srv.URL, owner, p)
	unit := cfg["units"].([]any)[0].(map[string]any)
	update := unitInput(unit["componentId"].(string), unit["environmentId"].(string))
	update["version"] = 3
	update["mode"] = "files"
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u, update, owner, origin), 200)
	expect(t, call(t, srv.URL, "PUT", path, projectrelease.RuntimeInput{Version: 4, Config: processDefinition("linux")}, owner, origin), 422)
	expect(t, call(t, srv.URL, "PUT", path, projectrelease.RuntimeInput{Version: 4, Config: &projectrelease.RuntimeConfig{Health: projectrelease.HealthConfig{Kind: "none"}}}, owner, origin), 204)
	state := readTargets(t, srv, owner, path)
	if state["processAllowed"] != false || state["healthAllowed"] != false {
		t.Fatal(fmt.Sprint(state))
	}
}
