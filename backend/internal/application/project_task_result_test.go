package application

import (
	"crypto/sha256"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"puppeteer/backend/internal/modules/projectrelease"
)

type frozenTaskPlan struct {
	pool                 *pgxpool.Pool
	srv                  *httptest.Server
	owner                *http.Cookie
	project, unit, plans string
	plan                 map[string]any
}

func taskRuntime() *projectrelease.RuntimeConfig {
	cfg := processDefinition("linux")
	cfg.Process.RunTimeoutSeconds = 30
	cfg.Health = projectrelease.HealthConfig{Kind: "none"}
	return cfg
}

func freezeTaskPlan(t *testing.T, cfg *projectrelease.RuntimeConfig) frozenTaskPlan {
	t.Helper()
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p := postID(t, srv, "/api/projects", map[string]any{"slug": "task-contract", "name": "Result contract"}, owner)
	base := "/api/projects/" + p
	component := componentInput()
	component["kind"] = "console"
	c := postID(t, srv, base+"/components", component, owner)
	e := postID(t, srv, base+"/environments", environmentInput(), owner)
	unit := unitInput(c, e)
	unit["mode"] = "task"
	u := postID(t, srv, base+"/units", unit, owner)
	path := base + "/units/" + u
	expect(t, call(t, srv.URL, "PUT", path+"/runtime", projectrelease.RuntimeInput{Config: cfg, Version: 1}, owner, origin), 204)
	data := projectZIP(t, "app")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: c, Version: "1.0", TargetOS: "linux", TargetArch: "amd64", SHA256: digest}, data)
	expect(t, r, 200)
	a := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", path+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: a, SHA256: digest, Version: 2}, owner, origin), 204)
	cred := postID(t, srv, "/api/admin/credentials", credInput("report-task"), owner)
	asset := postID(t, srv, "/api/admin/assets", assetInput("report-task", cred, ""), owner)
	postID(t, srv, path+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	r = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: a, SHA256: digest}}}, owner, origin)
	expect(t, r, 200)
	v := object(t, r)
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{
		Name: "report-task", UnitID: u, ReleaseVersionID: v["id"].(string), ManifestSHA256: v["manifestSha256"].(string),
		UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 1,
	}, owner, origin)
	expect(t, r, 200)
	return frozenTaskPlan{pool: pool, srv: srv, owner: owner, project: p, unit: path, plans: base + "/plans/", plan: object(t, r)}
}

func TestProjectTaskResultContractFrozen(t *testing.T) {
	cfg := taskRuntime()
	cfg.TaskResult = &projectrelease.TaskResultContract{SuccessExitCodes: []projectrelease.TaskExitCode{0, 3}, RequiredFiles: []string{"reports/summary.json"}}
	f := freezeTaskPlan(t, cfg)
	srv, owner, path, plan := f.srv, f.owner, f.unit, f.plan
	original := readTargets(t, srv, owner, path+"/runtime")["config"].(map[string]any)["taskResult"]
	if !reflect.DeepEqual(original, map[string]any{"successExitCodes": []any{float64(0), float64(3)}, "requiredFiles": []any{"reports/summary.json"}}) {
		t.Fatalf("unexpected saved contract %v", original)
	}
	cfg.TaskResult.RequiredFiles = []string{"reports/new.csv"}
	expect(t, call(t, srv.URL, "PUT", path+"/runtime", projectrelease.RuntimeInput{Config: cfg, Version: 4}, owner, origin), 204)
	frozen := readTargets(t, srv, owner, f.plans+plan["id"].(string))
	if frozen["configurationChanged"] != true || frozen["snapshotSha256"] != plan["snapshotSha256"] ||
		!reflect.DeepEqual(frozen["snapshot"].(map[string]any)["runtime"].(map[string]any)["taskResult"], original) {
		t.Fatal("previous plan lost its frozen task result contract")
	}
	cfg.TaskResult = nil
	expect(t, call(t, srv.URL, "PUT", path+"/runtime", projectrelease.RuntimeInput{Config: cfg, Version: 5}, owner, origin), 204)
	retained := readTargets(t, srv, owner, path+"/runtime")["config"].(map[string]any)["taskResult"].(map[string]any)
	if !reflect.DeepEqual(retained["requiredFiles"], []any{"reports/new.csv"}) {
		t.Fatal("legacy client removed success conditions")
	}
	expect(t, call(t, srv.URL, "PUT", path+"/runtime", projectrelease.RuntimeInput{Config: cfg, Version: 6, ClearTaskResult: true}, owner, origin), 204)
	if got := readTargets(t, srv, owner, path+"/runtime")["config"].(map[string]any)["taskResult"]; got != nil {
		t.Fatal("explicit clear retained the task result contract")
	}
}
