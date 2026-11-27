package application

import (
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projecttaskoutput"
	"testing"
	"time"
)

func TestTaskBindingProductionReviewAndMissedSchedule(t *testing.T) {
	cfg := localReportRuntime()
	cfg.TaskSchedule = &projectrelease.TaskScheduleConfig{Owner: "platform", Cron: "0 4 * * *", Timezone: "UTC", Misfire: "skip", Overlap: "skip"}
	f := freezeTaskPlan(t, cfg)
	base := "/api/projects/" + f.project
	s := f.plan["snapshot"].(map[string]any)
	asset := s["targets"].([]any)[0].(map[string]any)["assetId"].(string)
	env := s["environment"].(map[string]any)["id"].(string)
	role := postID(t, f.srv, "/api/admin/roles", map[string]any{"name": "task-review", "permissions": []string{"project.manage"}}, f.owner)
	reviewerID := postID(t, f.srv, "/api/admin/users", userInput("task-reviewer", []string{role}, nil), f.owner)
	addProjectMember(t, f.srv, f.owner, f.project, "task-reviewer", "viewer")
	grant := postID(t, f.srv, "/api/admin/grants", map[string]any{"userId": reviewerID, "resourceId": asset}, f.owner)
	update := environmentInput()
	update["tier"] = "production"
	update["version"] = 1
	expect(t, call(t, f.srv.URL, "PUT", base+"/environments/"+env, update, f.owner, origin), 200)
	policy := map[string]any{"configure": []string{}, "deploy": []string{}, "operate": []string{}, "approve": []string{reviewerID}, "requireApproval": true}
	expect(t, call(t, f.srv.URL, "PUT", base+"/environments/"+env+"/access-policy", map[string]any{"version": 2, "policy": policy}, f.owner, origin), 200)
	resp := call(t, f.srv.URL, "POST", base+"/plans", map[string]any{"name": "prod-task", "unitId": f.plan["unitId"], "releaseVersionId": f.plan["releaseVersionId"], "manifestSha256": s["manifestSha256"], "unitVersion": 4, "componentVersion": 1, "environmentVersion": 3}, f.owner, origin)
	expect(t, resp, 200)
	plan := object(t, resp)
	id := plan["id"].(string)
	digest := plan["snapshotSha256"].(string)
	path := f.plans + id
	input := map[string]string{"assetId": asset, "snapshotSha256": digest}
	expect(t, call(t, f.srv.URL, "POST", path+"/task-bindings", input, f.owner, origin), 422)
	review := postID(t, f.srv, path+"/reviews", projectrelease.ReviewInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: digest, Reason: "verify production task"}, f.owner)
	input["reviewId"] = review
	expect(t, call(t, f.srv.URL, "POST", path+"/task-bindings", input, f.owner, origin), 409)
	expect(t, call(t, f.srv.URL, "PUT", path+"/reviews/"+review, projectrelease.ReviewDecision{Version: 1, SnapshotSHA256: digest, Decision: "approved", Note: "checked"}, loginAs(t, f.srv, "task-reviewer"), origin), 200)
	resp = call(t, f.srv.URL, "POST", path+"/task-bindings", input, f.owner, origin)
	if resp.status != 200 {
		t.Fatalf("production binding failed: %d %s", resp.status, resp.body)
	}
	var packet projecttaskoutput.BindingPacket
	if err := json.Unmarshal(resp.body, &packet); err != nil {
		t.Fatal(err)
	}
	poll := projecttaskoutput.Poll{Mode: "register", PlanID: id, SnapshotSHA256: digest, DefinitionSHA256: digestTask(packet.Definition)}
	endpoint := "/api/project-task-bindings/" + packet.ID + "/poll"
	request := func(want int) projecttaskoutput.Assignment {
		raw, _ := json.Marshal(poll)
		r := bindingRequest(t, f.srv.URL, endpoint, raw, "application/json", packet.Token, nil)
		expect(t, r, want)
		var a projecttaskoutput.Assignment
		if want == 200 {
			if e := json.Unmarshal(r.body, &a); e != nil {
				t.Fatal(e)
			}
		}
		return a
	}
	request(200)
	poll.Mode = "tick"
	if _, err := f.pool.Exec(t.Context(), `UPDATE release_task_bindings SET next_at=now()-interval '1 day' WHERE id=$1`, packet.ID); err != nil {
		t.Fatal(err)
	}
	job := request(200)
	if job.Action == "run" && time.Now().UTC().Hour() != 4 {
		t.Fatal("unexpected catchup", job)
	}
	var skipped int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM release_task_occurrences WHERE binding_id=$1 AND state='missed'`, packet.ID).Scan(&skipped); err != nil || skipped != 1 {
		t.Fatal("missed schedule", skipped, err)
	}
	if job.Action == "run" {
		expect(t, call(t, f.srv.URL, "POST", path+"/task-bindings/"+packet.ID+"/resolve", map[string]string{"runId": job.RunID}, f.owner, origin), 204)
	}
	expect(t, call(t, f.srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, f.owner, origin), 204)
	request(403)
	postID(t, f.srv, "/api/admin/grants", map[string]any{"userId": reviewerID, "resourceId": asset}, f.owner)
	request(200)
	if _, err := f.pool.Exec(t.Context(), `UPDATE release_plan_reviews SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE id=$1`, review); err != nil {
		t.Fatal(err)
	}
	request(409)
	expect(t, call(t, f.srv.URL, "POST", path+"/task-bindings/"+packet.ID+"/run", map[string]string{"requestId": uuid.NewString()}, f.owner, origin), 409)
	if _, err := f.pool.Exec(t.Context(), `UPDATE release_plan_reviews SET expires_at=now()+interval '1 day' WHERE id=$1`, review); err != nil {
		t.Fatal(err)
	}
	request(200)
	expect(t, call(t, f.srv.URL, "DELETE", path+"/task-bindings/"+packet.ID, nil, f.owner, origin), 204)
	request(403)

}
