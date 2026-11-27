package application

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectsource"
	"sync"
	"sync/atomic"
	"testing"
)

func TestProjectBuildLifecycleAndLostResponse(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	project, _ := targetFixture(t, srv, owner, "build-lifecycle")
	cfg := configProject(t, srv.URL, owner, project)
	component := cfg["components"].([]any)[0].(map[string]any)["id"].(string)
	var base, correlation string
	var mu sync.Mutex
	var submits, stops atomic.Int32
	var lost, finished, cancelled, foreign atomic.Bool
	actions := func() []any {
		mu.Lock()
		defer mu.Unlock()
		id := correlation
		if foreign.Load() {
			id = uuid.NewString()
		}
		return []any{map[string]any{"parameters": []any{map[string]string{"name": projectsource.RequestParameter, "value": id}}}}
	}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "builder" || p != "build-secret-private" {
			t.Error("credential leaked or missing")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/crumbIssuer/api/json":
			w.WriteHeader(404)
		case "/job/app/api/json":
			if r.URL.Query().Get("tree") != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"builds": []any{map[string]any{"number": 8, "queueId": 42, "actions": actions()}}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"_class": "hudson.model.FreeStyleProject", "buildable": true, "url": base + "/job/app/", "property": []any{map[string]any{"parameterDefinitions": []any{map[string]string{"name": projectsource.RequestParameter, "type": "StringParameterDefinition"}}}}})
		case "/job/app/buildWithParameters":
			submits.Add(1)
			mu.Lock()
			correlation = r.FormValue(projectsource.RequestParameter)
			mu.Unlock()
			if lost.Load() {
				w.WriteHeader(503)
				return
			}
			w.Header().Set("Location", base+"/queue/item/42/")
			w.WriteHeader(201)
		case "/queue/api/json":
			fmt.Fprint(w, `{"items":[]}`)
		case "/queue/item/42/api/json":
			w.WriteHeader(404)
		case "/job/app/8/api/json":
			result := ""
			building := true
			if finished.Load() {
				building = false
				result = "SUCCESS"
			}
			if cancelled.Load() {
				building = false
				result = "ABORTED"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 8, "queueId": 42, "building": building, "result": result, "url": base + "/job/app/8/", "actions": actions()})
		case "/job/app/8/stop":
			stops.Add(1)
			cancelled.Store(true)
			w.WriteHeader(200)
		case "/job/app/8/consoleText":
			fmt.Fprint(w, "build-secret-private\nsafe build log")
		default:
			w.WriteHeader(404)
		}
	}))
	defer fixture.Close()
	base = fixture.URL
	a.config.ProjectJenkinsEndpoints = []string{base}
	root := "/api/projects/" + project
	r := call(t, srv.URL, "POST", root+"/secrets", projectrelease.SecretInput{Name: "BUILD_TOKEN", Value: "build-secret-private"}, owner, origin)
	expect(t, r, 200)
	secret := object(t, r)["id"].(string)
	sourceInput := projectrelease.SourceInput{Name: "Jenkins builds", ComponentID: component, Kind: "jenkins", Endpoint: base, Job: "app", Username: "builder", SecretID: secret, SecretVersion: 1}
	r = call(t, srv.URL, "POST", root+"/sources", sourceInput, owner, origin)
	expect(t, r, 200)
	source := object(t, r)["id"].(string)
	path := root + "/sources/" + source + "/builds"
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "build-viewer", "permissions": []string{"project.manage"}}, owner)
	postID(t, srv, "/api/admin/users", userInput("build-viewer", []string{role}, nil), owner)
	viewer := loginAs(t, srv, "build-viewer")
	addProjectMember(t, srv, owner, project, "build-viewer", "viewer")
	in := projectrelease.BuildInput{SourceVersion: 1, IdempotencyKey: uuid.NewString()}
	expect(t, call(t, srv.URL, "POST", path, in, viewer, origin), 403)
	ctx := context.Background()
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_build_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.builds.submitted' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_build_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_build_audit();`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", path, in, owner, origin), 503)
	if submits.Load() != 0 {
		t.Fatal("POST before durable intent")
	}
	if _, e := pool.Exec(ctx, "DROP TRIGGER reject_build_audit ON operation_logs"); e != nil {
		t.Fatal(e)
	}
	lost.Store(true)
	r = call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, r, 200)
	run := object(t, r)["id"].(string)
	if object(t, r)["state"] != "unknown" {
		t.Fatal("lost response not unknown")
	}
	again := call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, again, 200)
	if object(t, again)["id"] != run || submits.Load() != 1 {
		t.Fatal("duplicate build")
	}
	changed := in
	changed.SourceVersion = 2
	expect(t, call(t, srv.URL, "POST", path, changed, owner, origin), 409)
	fresh := in
	fresh.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", path, fresh, owner, origin), 409)
	rp := root + "/build-runs/" + run
	expect(t, call(t, srv.URL, "POST", rp+"/refresh", map[string]any{}, viewer, origin), 403)
	r = call(t, srv.URL, "POST", rp+"/refresh", map[string]any{}, owner, origin)
	expect(t, r, 200)
	if object(t, r)["state"] != "running" || object(t, r)["number"] != float64(8) {
		t.Fatal("correlation recovery", string(r.body))
	}
	version := object(t, r)["version"].(float64)
	expect(t, call(t, srv.URL, "POST", rp+"/log", map[string]any{}, viewer, origin), 403)
	r = call(t, srv.URL, "POST", rp+"/log", map[string]any{}, owner, origin)
	expect(t, r, 200)
	if object(t, r)["text"] != "[REDACTED]\nsafe build log" {
		t.Fatal("unsafe log")
	}
	foreign.Store(true)
	r = call(t, srv.URL, "POST", rp+"/refresh", map[string]any{}, owner, origin)
	expect(t, r, 200)
	if object(t, r)["state"] != "unknown" {
		t.Fatal("foreign build trusted")
	}
	foreign.Store(false)
	expect(t, call(t, srv.URL, "POST", rp+"/cancel", map[string]any{"version": version}, owner, origin), 409)
	r = call(t, srv.URL, "POST", rp+"/refresh", map[string]any{}, owner, origin)
	expect(t, r, 200)
	version = object(t, r)["version"].(float64)
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_cancel_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.builds.cancel_requested' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_cancel_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_cancel_audit();`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", rp+"/cancel", map[string]any{"version": version}, owner, origin), 503)
	if stops.Load() != 0 {
		t.Fatal("stop before audit")
	}
	if _, e := pool.Exec(ctx, "DROP TRIGGER reject_cancel_audit ON operation_logs"); e != nil {
		t.Fatal(e)
	}
	r = call(t, srv.URL, "POST", rp+"/cancel", map[string]any{"version": version}, owner, origin)
	expect(t, r, 200)
	if object(t, r)["state"] != "cancelled" || stops.Load() != 1 {
		t.Fatal("cancel proof", string(r.body))
	}
	expect(t, call(t, srv.URL, "GET", path, nil, viewer, origin), 200)
	// A restart/restore must not dispatch active records. Quarantine blocks remote operations.
	if e := a.QuarantineRestoredState(ctx, "build-restore"); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", rp+"/refresh", map[string]any{}, owner, origin), 401)
	var quarantined bool
	if e := pool.QueryRow(ctx, "SELECT quarantined FROM release_build_runs WHERE id=$1", run).Scan(&quarantined); e != nil || !quarantined {
		t.Fatal("restore quarantine", e)
	}
	if submits.Load() != 1 {
		t.Fatal("recovery resubmitted build")
	}
}
