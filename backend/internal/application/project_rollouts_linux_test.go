//go:build linux

package application

import (
	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"testing"
)

func TestProjectRolloutAdmissionFailureRecoveryAndReceipts(t *testing.T) {
	f := newPlanScheduleFixture(t)
	path := f.base + "/rollouts"
	input := projectrelease.RolloutInput{Name: "rollout", IdempotencyKey: uuid.NewString(), Steps: []projectrelease.RolloutStep{{PlanID: f.file.Plan}}, BatchSize: 1, TrafficMode: "external-drain"}
	request := func(method, route string, data any, status int) map[string]any {
		t.Helper()
		r := call(t, f.srv.URL, method, route, data, f.owner, origin)
		expect(t, r, status)
		if status == 200 {
			return object(t, r)
		}
		return nil
	}
	initial := request("POST", path, input, 200)
	id := initial["id"].(string)
	if request("POST", path, input, 200)["id"] != id {
		t.Fatal("duplicate rollout")
	}
	action := func(op string, version int, attest bool, status int) map[string]any {
		t.Helper()
		return request("POST", path+"/"+id+"/"+op, map[string]any{"version": version, "healthy": 0, "drained": attest, "serving": true, "note": "lab capacity check"}, status)
	}
	create := f.base + "/plans/" + f.file.Plan + "/file-runs"
	request("POST", create, f.file.Input, 409)
	action("open", 1, false, 409)
	action("open", 1, true, 200)
	action("advance", 2, true, 409)
	request("POST", create, f.file.Input, 409)
	f.file.Input.Rollout = &projectrelease.RolloutBinding{ID: id, Version: 2}
	run := request("POST", create, f.file.Input, 200)["id"].(string)
	request("POST", f.base+"/file-runs/"+run+"/cancel", map[string]any{}, 204)
	paused := request("GET", path+"/"+id, nil, 200)
	if paused["state"] != "paused" || paused["reason"] != "failure_limit" {
		t.Fatal("lost automatic pause", paused["state"], paused["reason"])
	}
	next := f.file.Input
	next.IdempotencyKey = uuid.NewString()
	request("POST", create, next, 409)
	action("resume", 2, true, 409)
	action("resume", 3, true, 200)
	request("POST", create, next, 409)
	next.Rollout = &projectrelease.RolloutBinding{ID: id, Version: 4}
	run = request("POST", create, next, 200)["id"].(string)
	request("POST", f.base+"/file-runs/"+run+"/start", map[string]any{}, 204)
	detail := request("GET", path+"/"+id, nil, 200)
	target := detail["targets"].([]any)[0].(map[string]any)
	if target["runId"] != run || target["verified"] != true {
		t.Fatal("current receipt mismatch", target)
	}
	completed := action("advance", 4, false, 200)
	if completed["state"] != "succeeded" {
		t.Fatal("incomplete", completed["state"])
	}
	action("resume", 5, true, 409)
}

func TestProjectRolloutCapacityExcludesQuarantinedPeer(t *testing.T) {
	f := newPlanScheduleFixture(t)
	cred := postID(t, f.srv, "/api/admin/credentials", credInput("rollout-peer"), f.owner)
	peer := postID(t, f.srv, "/api/admin/assets", assetInput("rollout-peer", cred, ""), f.owner)
	postID(t, f.srv, f.base+"/units/"+f.file.Unit+"/targets", map[string]any{"assetId": peer, "version": 5}, f.owner)
	p := readTargets(t, f.srv, f.owner, f.base+"/plans/"+f.file.Plan)
	plan := postID(t, f.srv, f.base+"/plans", projectrelease.ReleasePlanInput{Name: "two-assets", UnitID: f.file.Unit, UnitVersion: 6, ComponentVersion: 1, EnvironmentVersion: 1, ReleaseVersionID: p["releaseVersionId"].(string), ManifestSHA256: p["snapshot"].(map[string]any)["manifestSha256"].(string)}, f.owner)
	r := call(t, f.srv.URL, "POST", f.base+"/rollouts", projectrelease.RolloutInput{Name: "capacity", Steps: []projectrelease.RolloutStep{{PlanID: plan}}, BatchSize: 1, MinAvailable: 1, TrafficMode: "downtime", IdempotencyKey: uuid.NewString()}, f.owner, origin)
	expect(t, r, 200)
	out := object(t, r)
	rows := out["targets"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["batch"] != float64(1) || rows[1].(map[string]any)["batch"] != float64(2) {
		t.Fatal("incorrect target batches", rows)
	}
	outside := rows[1].(map[string]any)["assetId"].(string)
	f.exec(t, "INSERT INTO release_file_instances(project_id,unit_id,asset_id,runner_id,quarantined) VALUES($1,$2,$3,$4,true)", f.file.Project, f.file.Unit, outside, f.file.Agent.AgentID)
	path := f.base + "/rollouts/" + out["id"].(string) + "/open"
	open := func(n int, status int) {
		t.Helper()
		expect(t, call(t, f.srv.URL, "POST", path, map[string]any{"version": 1, "healthy": n}, f.owner, origin), status)
	}
	open(1, 409)
	f.exec(t, "UPDATE release_file_instances SET quarantined=false WHERE unit_id=$1 AND asset_id=$2", f.file.Unit, outside)
	open(0, 409)
	open(1, 200)
}
