package application

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
)

// Bind the actual product-generated reverse-proxy ZIP to a frozen IIS plan.
func freezeProxyRolloutPlan(t *testing.T, srv *httptest.Server, owner *http.Cookie, project, unit, component, asset string) string {
	t.Helper()
	base := "/api/projects/" + project
	path := base + "/units/" + unit
	pkg := call(t, srv.URL, "GET", path+"/runtime/iis-proxy-package", nil, owner, origin)
	expect(t, pkg, 200)
	digest := fmt.Sprintf("%x", sha256.Sum256(pkg.body))
	upload := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: component, Version: "proxy-v1", TargetOS: "windows", TargetArch: "amd64", SHA256: digest}, pkg.body)
	expect(t, upload, 200)
	artifact := object(t, upload)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", path+"/artifact", projectrelease.UnitArtifactInput{Version: 2, ArtifactID: artifact, SHA256: digest}, owner, origin), 204)
	postID(t, srv, path+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	release := call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "proxy-v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: digest}}}, owner, origin)
	expect(t, release, 200)
	v := object(t, release)
	return postID(t, srv, base+"/plans", projectrelease.ReleasePlanInput{Name: "iis-proxy-plan", UnitID: unit, UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 1, ReleaseVersionID: v["id"].(string), ManifestSHA256: v["manifestSha256"].(string)}, owner)
}
func TestProjectRolloutIISProxyAndDrift(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	project, _, asset, env, _, original, _ := windowsPlanFixture(t, srv, owner, false)
	component := original["snapshot"].(map[string]any)["artifact"].(map[string]any)["componentId"].(string)
	base := "/api/projects/" + project
	in := unitInput(component, env)
	in["slug"], in["mode"], in["targetOS"] = "proxy", "iis-proxy", "windows"
	unit := postID(t, srv, base+"/units", in, owner)
	cfg := &projectrelease.RuntimeConfig{Health: projectrelease.HealthConfig{Kind: "http", Port: 8080, Path: "/", ExpectedStatus: 200, TimeoutSeconds: 5, IntervalSeconds: 10, Attempts: 3}, Deployment: &projectrelease.DeploymentConfig{Directory: `C:\sites\proxy`, RetainVersions: 2, IIS: &projectrelease.IISConfig{SiteName: "proxy", ApplicationPool: "proxy", ManagedRuntimeVersion: "none", PipelineMode: "Integrated", UpstreamPort: 3000, Bindings: []projectrelease.IISBinding{{Protocol: "http", IPAddress: "*", Port: 8080}}}}}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+unit+"/runtime", projectrelease.RuntimeInput{Version: 1, Config: cfg}, owner, origin), 204)
	plan := freezeProxyRolloutPlan(t, srv, owner, project, unit, component, asset)
	assertRolloutListEligibility(t, srv, owner, project, plan, true)
	postID(t, srv, base+"/rollouts", projectrelease.RolloutInput{Name: "proxy", IdempotencyKey: uuid.NewString(), Steps: []projectrelease.RolloutStep{{PlanID: plan}}, BatchSize: 1, TrafficMode: "downtime"}, owner)
	report := readTargets(t, srv, owner, base+"/plans/"+plan+"/drift")
	if report["mode"] != "iis-proxy" || report["targets"].([]any)[0].(map[string]any)["status"] != "unverified" {
		t.Fatal(report)
	}
	fixed := projectrelease.PlanSnapshot{Unit: projectrelease.Unit{UnitInput: projectrelease.UnitInput{Mode: "iis-proxy", TargetOS: "windows"}}}
	if store, ok := storageForDrift(fixed); !ok || store.runs != "release_file_runs" {
		t.Fatal("proxy receipt storage", store, ok)
	}
}

func assertRolloutListEligibility(t *testing.T, srv *httptest.Server, owner *http.Cookie, project, plan string, want bool) {
	t.Helper()
	data := readTargets(t, srv, owner, "/api/projects/"+project+"/plans")
	for _, entry := range data["items"].([]any) {
		row := entry.(map[string]any)
		if row["id"] == plan {
			if row["rolloutEligible"] != want {
				t.Fatalf("plan %s: rolloutEligible %v, want %v", plan, row["rolloutEligible"], want)
			}
			return
		}
	}
	t.Fatal("missing frozen plan", plan)
}
