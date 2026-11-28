package application

import (
	"context"
	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"testing"
)

func TestProjectPlanReviewLifecycle(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "plan-reviewer", "permissions": []string{"project.manage"}}, owner)
	reviewerID := postID(t, srv, "/api/admin/users", userInput("plan-reviewer", []string{role}, nil), owner)
	reviewer := loginAs(t, srv, "plan-reviewer")
	f := planFixture(t, srv, owner, "plan-review")
	base := "/api/projects/" + f.Project
	addProjectMember(t, srv, owner, f.Project, "plan-reviewer", "viewer")
	postID(t, srv, "/api/admin/grants", map[string]any{"userId": reviewerID, "resourceId": f.Asset}, owner)
	policy := map[string]any{"configure": []string{}, "deploy": []string{}, "approve": []string{reviewerID}, "operate": []string{}, "requireApproval": true}
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+f.Environment+"/access-policy", map[string]any{"version": 2, "policy": policy}, owner, origin), 200)
	f.Input.EnvironmentVersion = 3
	r := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	planID := plan["id"].(string)
	digest := plan["snapshotSha256"].(string)
	path := base + "/plans/" + planID + "/reviews"
	input := projectrelease.ReviewInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: digest, Reason: "release test"}
	r = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, r, 200)
	review := object(t, r)
	id := review["id"].(string)
	r = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, r, 200)
	if object(t, r)["id"] != id {
		t.Fatal("idempotency lost")
	}
	changed := input
	changed.Reason = "different"
	expect(t, call(t, srv.URL, "POST", path, changed, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", path, input, reviewer, origin), 403)
	decision := projectrelease.ReviewDecision{Version: 1, SnapshotSHA256: digest, Decision: "approved", Note: "checked"}
	expect(t, call(t, srv.URL, "PUT", path+"/"+id, decision, owner, origin), 403)
	if _, err := pool.Exec(context.Background(), `CREATE FUNCTION reject_review_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.review.approved' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_review_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_review_audit();`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "PUT", path+"/"+id, decision, reviewer, origin), 503)
	var retainedState string
	if err := pool.QueryRow(context.Background(), "SELECT state FROM release_plan_reviews WHERE id=$1", id).Scan(&retainedState); err != nil || retainedState != "pending" {
		t.Fatal("audit did not roll back decision", err, retainedState)
	}
	if _, err := pool.Exec(context.Background(), "DROP TRIGGER reject_review_audit ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "PUT", path+"/"+id, decision, reviewer, origin), 200)
	expect(t, call(t, srv.URL, "PUT", path+"/"+id, decision, reviewer, origin), 409)
	var ownerID string
	if err := pool.QueryRow(context.Background(), "SELECT owner_id FROM release_projects WHERE id=$1", f.Project).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	service := projectrelease.New(a.db)
	validate := func() error {
		return a.db.Within(context.Background(), func(ctx context.Context) error {
			return service.ValidatePlanReview(ctx, ownerID, f.Project, planID, id, projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1")))
		})
	}
	if err := validate(); err != nil {
		t.Fatal("approved run rejected", err)
	}
	// Revocation invalidates an already approved decision at consumption time.
	if _, err := pool.Exec(context.Background(), "UPDATE users SET status='disabled' WHERE id=$1", reviewerID); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil {
		t.Fatal("disabled reviewer approval remained valid")
	}
	if _, err := pool.Exec(context.Background(), "UPDATE users SET status='enabled' WHERE id=$1", reviewerID); err != nil {
		t.Fatal(err)
	}
	// Expiry also blocks consumption even if the recorded state remains approved.
	if _, err := pool.Exec(context.Background(), "UPDATE release_plan_reviews SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil {
		t.Fatal("expired approval accepted")
	}
	if _, err := pool.Exec(context.Background(), "UPDATE release_plan_reviews SET expires_at=now()+interval '1 hour' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if err := a.db.Within(context.Background(), service.QuarantineReviews); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil {
		t.Fatal("restored approval accepted")
	}
	input.IdempotencyKey = uuid.NewString()
	r = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, r, 200)
	second := object(t, r)["id"].(string)
	// Any environment change invalidates the snapshot and prevents approval.
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+f.Environment+"/variables", map[string]any{"version": 3, "items": []any{}}, owner, origin), 204)
	expect(t, call(t, srv.URL, "PUT", path+"/"+second, decision, reviewer, origin), 409)
	r = call(t, srv.URL, "GET", path, nil, owner, origin)
	expect(t, r, 200)
	listing := object(t, r)
	if listing["canRequest"] != false {
		t.Fatal("stale plan request advertised")
	}
	for _, item := range listing["items"].([]any) {
		if item.(map[string]any)["contextChanged"] != true {
			t.Fatal("stale review unmarked")
		}
	}
	decision.Decision = "cancelled"
	expect(t, call(t, srv.URL, "PUT", path+"/"+second, decision, owner, origin), 200)
	expect(t, call(t, srv.URL, "DELETE", base+"/plans/"+planID, nil, owner, origin), 409)
}
