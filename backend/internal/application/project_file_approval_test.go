//go:build linux

package application

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"os"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectfilejob"
	"testing"
)

func TestProjectFileRunEnforcesApprovalAtDispatch(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "file-approval")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "file-reviewer", "permissions": []string{"project.manage"}}, owner)
	reviewerID := postID(t, srv, "/api/admin/users", userInput("file-reviewer", []string{role}, nil), owner)
	reviewer := loginAs(t, srv, "file-reviewer")
	addProjectMember(t, srv, owner, f.Project, "file-reviewer", "viewer")
	postID(t, srv, "/api/admin/grants", map[string]any{"userId": reviewerID, "resourceId": f.Asset}, owner)
	r := call(t, srv.URL, "GET", base+"/plans/"+f.Plan, nil, owner, origin)
	expect(t, r, 200)
	var old projectrelease.ReleasePlanDetail
	if err := json.Unmarshal(r.body, &old); err != nil {
		t.Fatal(err)
	}
	policy := map[string]any{"configure": []string{}, "deploy": []string{}, "approve": []string{reviewerID}, "operate": []string{}, "requireApproval": true}
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+old.Snapshot.Environment.ID+"/access-policy", map[string]any{"version": old.Snapshot.Environment.Version, "policy": policy}, owner, origin), 200)
	input := projectrelease.ReleasePlanInput{Name: "approved-files", UnitID: f.Unit, ReleaseVersionID: old.ReleaseVersionID, ManifestSHA256: old.Snapshot.ManifestSHA256, UnitVersion: old.Snapshot.Unit.Version, ComponentVersion: old.Snapshot.Component.Version, EnvironmentVersion: old.Snapshot.Environment.Version + 1}
	r = call(t, srv.URL, "POST", base+"/plans", input, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	f.Plan = plan["id"].(string)
	f.Input.SnapshotSHA256 = plan["snapshotSha256"].(string)
	path := base + "/plans/" + f.Plan + "/file-runs"
	expect(t, call(t, srv.URL, "POST", path, f.Input, owner, origin), 422)
	reviews := base + "/plans/" + f.Plan + "/reviews"
	r = call(t, srv.URL, "POST", reviews, projectrelease.ReviewInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: f.Input.SnapshotSHA256, Reason: "checked artifact and target"}, owner, origin)
	expect(t, r, 200)
	f.Input.ReviewID = object(t, r)["id"].(string)
	decision := projectrelease.ReviewDecision{Version: 1, SnapshotSHA256: f.Input.SnapshotSHA256, Decision: "approved", Note: "ready"}
	expect(t, call(t, srv.URL, "PUT", reviews+"/"+f.Input.ReviewID, decision, owner, origin), 403)
	expect(t, call(t, srv.URL, "POST", path, f.Input, owner, origin), 409)
	expect(t, call(t, srv.URL, "PUT", reviews+"/"+f.Input.ReviewID, decision, reviewer, origin), 200)
	r = call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	// Revocation after queuing must be checked before committing a dispatch.
	if _, err := pool.Exec(ctx, "UPDATE users SET status='disabled' WHERE id=$1", reviewerID); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 403)
	root, err := os.OpenRoot(f.Directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	view, err := projectfilejob.Inspect(ctx, root, projectfilejob.Owner{ProjectID: f.Project, UnitID: f.Unit, TargetID: f.Asset, RunnerID: f.Agent.AgentID})
	if err != nil || len(view.Records) != 0 {
		t.Fatal("revoked approval dispatched", view, err)
	}
	if _, err = pool.Exec(ctx, "UPDATE users SET status='enabled' WHERE id=$1", reviewerID); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 204)
	f.Input.IdempotencyKey = uuid.NewString()
	r = call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, r, 200)
	next := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+next+"/cancel", map[string]any{}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+next+"/start", map[string]any{}, owner, origin), 409)
	view, err = projectfilejob.Inspect(ctx, root, view.Owner)
	if err != nil || len(view.Records) != 1 {
		t.Fatal("cancelled queue executed", view, err)
	}
}
