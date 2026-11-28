//go:build linux

package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectRolloutTwoComponentsRequireFreshPredecessor(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, app, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	first := fileRunFixture(t, app, srv, owner, "rollout-dependencies")
	base := "/api/projects/" + first.Project
	request := func(method, path string, body any, status int) map[string]any {
		t.Helper()
		r := call(t, srv.URL, method, path, body, owner, origin)
		expect(t, r, status)
		if status == 200 {
			return object(t, r)
		}
		return nil
	}
	firstSnap := request("GET", base+"/plans/"+first.Plan, nil, 200)["snapshot"].(map[string]any)
	component := componentInput()
	component["slug"] = "second-component"
	secondComponent := postID(t, srv, base+"/components", component, owner)
	spec := unitInput(secondComponent, firstSnap["environment"].(map[string]any)["id"].(string))
	spec["slug"] = "second-component"
	spec["mode"] = "files"
	secondUnit := postID(t, srv, base+"/units", spec, owner)
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := &projectrelease.RuntimeConfig{Health: projectrelease.HealthConfig{Kind: "none"}, Deployment: &projectrelease.DeploymentConfig{Directory: root, RetainVersions: 3}}
	request("PUT", base+"/units/"+secondUnit+"/runtime", projectrelease.RuntimeInput{Version: 1, Config: cfg}, 204)
	data := projectZIP(t, "second.txt")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: secondComponent, Version: "v1", TargetOS: "linux", TargetArch: "amd64", SHA256: sha}, data)
	expect(t, r, 200)
	secondArtifact := object(t, r)["id"].(string)
	request("PUT", base+"/units/"+secondUnit+"/artifact", projectrelease.UnitArtifactInput{Version: 2, ArtifactID: secondArtifact, SHA256: sha}, 204)
	cred := postID(t, srv, "/api/admin/credentials", credInput("rollout-secondary"), owner)
	asset := postID(t, srv, "/api/admin/assets", assetInput("rollout-secondary", cred, ""), owner)
	postID(t, srv, base+"/units/"+secondUnit+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	runner := enrolledProbeAgent(t, srv, owner)
	runner.ProbeAssetID = asset
	runner.FileUnits = []agent.FileUnit{{ProjectID: first.Project, UnitID: secondUnit, Root: root}}
	ctx := context.Background()
	if err := app.bindAgentProbe(ctx, first.Actor, runner.AgentID, asset, 1, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := agent.InitFileUnits(ctx, runner); err != nil {
		t.Fatal(err)
	}
	startProbeAgent(t, runner)
	firstArtifact := firstSnap["artifact"].(map[string]any)
	version := request("POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "v2", Items: []projectrelease.VersionArtifactInput{
		{ArtifactID: firstArtifact["artifactId"].(string), SHA256: firstArtifact["sha256"].(string)}, {ArtifactID: secondArtifact, SHA256: sha},
	}}, 200)
	plan := func(name, unit string, unitVersion int64) map[string]any {
		return request("POST", base+"/plans", projectrelease.ReleasePlanInput{Name: name, UnitID: unit, UnitVersion: unitVersion, ComponentVersion: 1, EnvironmentVersion: 1, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string)}, 200)
	}
	firstPlan := plan("first-wave", first.Unit, 5)
	secondPlan := plan("next-wave", secondUnit, 4)
	a, b := firstPlan["id"].(string), secondPlan["id"].(string)
	input := projectrelease.RolloutInput{Name: "dependency campaign", IdempotencyKey: uuid.NewString(), Steps: []projectrelease.RolloutStep{{PlanID: b, DependsOn: []string{a}}, {PlanID: a}}, BatchSize: 1, TrafficMode: "downtime"}
	path := base + "/rollouts"
	d := request("POST", path, input, 200)
	targets := d["targets"].([]any)
	if targets[0].(map[string]any)["planId"] != a || targets[1].(map[string]any)["batch"] != float64(2) {
		t.Fatal("wrong dependency order", targets)
	}
	id := d["id"].(string)
	action := func(op string, v int, status int) map[string]any {
		return request("POST", path+"/"+id+"/"+op, map[string]any{"version": v, "healthy": 0, "serving": true}, status)
	}
	createRun := func(p map[string]any, target string, v int64, status int) map[string]any {
		return request("POST", base+"/plans/"+p["id"].(string)+"/file-runs", projectrelease.FileRunInput{AssetID: target, SnapshotSHA256: p["snapshotSha256"].(string), IdempotencyKey: uuid.NewString(), Rollout: &projectrelease.RolloutBinding{ID: id, Version: v}}, status)
	}
	action("open", 1, 200)
	createRun(secondPlan, asset, 2, 409)
	run1 := createRun(firstPlan, first.Asset, 2, 200)["id"].(string)
	action("pause", 2, 200)
	request("POST", base+"/file-runs/"+run1+"/start", map[string]any{}, 409)
	action("resume", 3, 200)
	request("POST", base+"/file-runs/"+run1+"/start", map[string]any{}, 204)
	action("advance", 4, 200)
	action("open", 5, 200)
	quarantine := func(value bool) {
		if _, err := pool.Exec(ctx, "UPDATE release_file_instances SET quarantined=$3 WHERE unit_id=$1 AND asset_id=$2", first.Unit, first.Asset, value); err != nil {
			t.Fatal(err)
		}
	}
	quarantine(true)
	createRun(secondPlan, asset, 6, 409)
	quarantine(false)
	run2 := createRun(secondPlan, asset, 6, 200)["id"].(string)
	quarantine(true)
	request("POST", base+"/file-runs/"+run2+"/start", map[string]any{}, 409)
	quarantine(false)
	request("POST", base+"/file-runs/"+run2+"/start", map[string]any{}, 204)
	if action("advance", 6, 200)["state"] != "succeeded" {
		t.Fatal("second wave incomplete")
	}
}
