//go:build linux

package application

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectReleaseOverviewRequiresFinalRolloutAcceptance(t *testing.T) {
	f := newPlanScheduleFixture(t)
	plan := f.file.Plan
	request := func(method, route string, data any, status int) map[string]any {
		t.Helper()
		r := call(t, f.srv.URL, method, f.base+route, data, f.owner, origin)
		expect(t, r, status)
		if status == 200 {
			return object(t, r)
		}
		return nil
	}
	verified := func() []any { return request("GET", "/release-overview", nil, 200)["verified"].([]any) }
	if len(verified()) != 0 {
		t.Fatal("unexecuted plan was marked verified")
	}
	rollout := request("POST", "/rollouts", projectrelease.RolloutInput{Name: "summary", IdempotencyKey: uuid.NewString(), Steps: []projectrelease.RolloutStep{{PlanID: plan}}, BatchSize: 1, TrafficMode: "downtime"}, 200)
	path := "/rollouts/" + rollout["id"].(string)
	request("POST", path+"/open", map[string]any{"version": 1, "healthy": 0}, 200)
	f.file.Input.Rollout = &projectrelease.RolloutBinding{ID: rollout["id"].(string), Version: 2}
	run := request("POST", "/plans/"+plan+"/file-runs", f.file.Input, 200)["id"].(string)
	request("POST", "/file-runs/"+run+"/start", map[string]any{}, 204)
	if len(verified()) != 0 {
		t.Fatal("target completion counted before rollout acceptance")
	}
	request("POST", path+"/advance", map[string]any{"version": 2, "healthy": 0, "serving": true}, 200)
	results := verified()
	if len(results) != 1 {
		t.Fatalf("expected one verified plan, got %v", results)
	}
	result := results[0].(map[string]any)
	if result["planId"] != plan || result["unitId"] != f.file.Unit || result["version"] != "v1" || result["checkedAt"] == nil {
		t.Fatal(result)
	}
	f.exec(t, "UPDATE release_file_instances SET quarantined=true WHERE project_id=$1 AND unit_id=$2", f.file.Project, f.file.Unit)
	if len(verified()) != 0 {
		t.Fatal("quarantined target counted as verified")
	}

	// A successful standalone run still cannot verify a two-target fixed plan.
	f.exec(t, "UPDATE release_file_instances SET quarantined=false WHERE project_id=$1 AND unit_id=$2", f.file.Project, f.file.Unit)
	credential := postID(t, f.srv, "/api/admin/credentials", credInput("overview-second"), f.owner)
	second := postID(t, f.srv, "/api/admin/assets", assetInput("overview-second", credential, ""), f.owner)
	postID(t, f.srv, f.base+"/units/"+f.file.Unit+"/targets", map[string]any{"assetId": second, "version": 5}, f.owner)
	original := readTargets(t, f.srv, f.owner, f.base+"/plans/"+plan)
	multi := request("POST", "/plans", projectrelease.ReleasePlanInput{Name: "two-targets", UnitID: f.file.Unit, UnitVersion: 6, ComponentVersion: 1, EnvironmentVersion: 1, ReleaseVersionID: original["releaseVersionId"].(string), ManifestSHA256: original["snapshot"].(map[string]any)["manifestSha256"].(string)}, 200)
	input := projectrelease.FileRunInput{IdempotencyKey: uuid.NewString(), AssetID: f.file.Asset, SnapshotSHA256: multi["snapshotSha256"].(string)}
	single := request("POST", "/plans/"+multi["id"].(string)+"/file-runs", input, 200)["id"].(string)
	request("POST", "/file-runs/"+single+"/start", map[string]any{}, 204)
	if len(verified()) != 0 {
		t.Fatal("partially completed plan or superseded revision counted as verified")
	}
}

func TestProjectReleaseOverviewPendingReviews(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "overview reviewer", "permissions": []string{"project.manage"}}, owner)
	reviewerID := postID(t, srv, "/api/admin/users", userInput("overview-reviewer", []string{role}, nil), owner)
	reviewer := loginAs(t, srv, "overview-reviewer")
	f := planFixture(t, srv, owner, "overview-review")
	base := "/api/projects/" + f.Project
	overview := base + "/release-overview"
	expect(t, call(t, srv.URL, "GET", overview, nil, reviewer, origin), 404)
	addProjectMember(t, srv, owner, f.Project, "overview-reviewer", "viewer")
	policy := map[string]any{"configure": []string{}, "deploy": []string{}, "approve": []string{reviewerID}, "operate": []string{}, "requireApproval": true}
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+f.Environment+"/access-policy", map[string]any{"version": 2, "policy": policy}, owner, origin), 200)
	f.Input.EnvironmentVersion = 3
	created := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, created, 200)
	plan := object(t, created)
	path := base + "/plans/" + plan["id"].(string) + "/reviews"
	input := projectrelease.ReviewInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), Reason: "private review reason"}
	id := postID(t, srv, path, input, owner)
	check := func(user *http.Cookie, n int) {
		t.Helper()
		r := call(t, srv.URL, "GET", overview, nil, user, origin)
		expect(t, r, 200)
		result := object(t, r)
		if result["pendingCount"] != float64(n) || len(result["pending"].([]any)) != n {
			t.Fatal(result)
		}
		if strings.Contains(string(r.body), f.Asset) || strings.Contains(string(r.body), input.Reason) {
			t.Fatal("exposed private target or review details")
		}
	}
	check(owner, 0)
	check(reviewer, 1)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "UPDATE release_plan_reviews SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	check(reviewer, 0)
	if _, err := pool.Exec(ctx, "UPDATE release_plan_reviews SET expires_at=now()+interval '1 hour' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+f.Environment+"/variables", map[string]any{"version": 3, "items": []any{}}, owner, origin), 204)
	check(reviewer, 0)
}
