//go:build linux

package application

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"

	"puppeteer/backend/internal/modules/projectrelease"
)

// Use the standard authenticated API, a real TLS Agent and the actual file
// release receipt. Creating the destination draft must never deploy it.
func TestProjectPromoteVerifiedVersion(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "promote")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	plans := base + "/plans"
	source := readTargets(t, srv, owner, plans+"/"+f.Plan)
	snap := source["snapshot"].(map[string]any)
	artifact := snap["artifact"].(map[string]any)
	component := artifact["componentId"].(string)
	env := postID(t, srv, base+"/environments", map[string]any{"slug": "prod", "name": "Production", "tier": "production"}, owner)
	unit := unitInput(component, env)
	unit["slug"], unit["mode"] = "api-prod", "files"
	dest := postID(t, srv, base+"/units", unit, owner)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+dest+"/artifact", projectrelease.UnitArtifactInput{Version: 1, ArtifactID: artifact["artifactId"].(string), SHA256: artifact["sha256"].(string)}, owner, origin), 204)
	postID(t, srv, base+"/units/"+dest+"/targets", map[string]any{"assetId": f.Asset, "version": 2}, owner)
	in := projectrelease.ReleasePlanInput{PromotionSourcePlanID: f.Plan, Name: "production-v1", UnitID: dest, ReleaseVersionID: source["releaseVersionId"].(string), ManifestSHA256: snap["manifestSha256"].(string), UnitVersion: 3, ComponentVersion: 1, EnvironmentVersion: 1}
	request := func(in projectrelease.ReleasePlanInput) result {
		return call(t, srv.URL, "POST", plans, in, owner, origin)
	}
	expect(t, request(in), 409)
	runID := postID(t, srv, plans+"/"+f.Plan+"/file-runs", f.Input, owner)
	expect(t, request(in), 409)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+runID+"/start", map[string]any{}, owner, origin), 204)
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "promotion team", "permissions": []string{"project.manage"}}, owner)
	uid := postID(t, srv, "/api/admin/users", userInput("promote-editor", []string{role}, nil), owner)
	addProjectMember(t, srv, owner, f.Project, "promote-editor", "maintainer")
	editor := loginAs(t, srv, "promote-editor")
	postID(t, srv, "/api/admin/grants", map[string]any{"userId": uid, "resourceId": f.Asset}, owner)
	// Configuration rights alone cannot attest deployments from the source environment.
	expect(t, call(t, srv.URL, "POST", plans, in, editor, origin), 403)

	// The earlier success cannot authorize promotion while that asset is reserved.
	pending := f.Input
	pending.IdempotencyKey = uuid.NewString()
	pendingID := postID(t, srv, plans+"/"+f.Plan+"/file-runs", pending, owner)
	expect(t, request(in), 409)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+pendingID+"/cancel", map[string]any{}, owner, origin), 204)
	setQuarantine := func(value bool) {
		t.Helper()
		if _, err := pool.Exec(ctx, "UPDATE release_file_instances SET quarantined=$1 WHERE unit_id=$2 AND asset_id=$3", value, f.Unit, f.Asset); err != nil {
			t.Fatal(err)
		}
	}
	setQuarantine(true)
	expect(t, request(in), 409)
	setQuarantine(false)

	var wg sync.WaitGroup
	responses := make(chan result, 2)
	for _, name := range []string{"production-v1", "production-retry"} {
		candidate := in
		candidate.Name = name
		wg.Add(1)
		go func() { defer wg.Done(); responses <- request(candidate) }()
	}
	wg.Wait()
	close(responses)
	var created string
	var conflicts int
	for r := range responses {
		if r.status == 409 {
			conflicts++
			continue
		}
		expect(t, r, 200)
		d := object(t, r)
		created = d["id"].(string)
		if d["promotionSourcePlanId"] != f.Plan || d["releaseVersionId"] != in.ReleaseVersionID || d["status"] != "draft" || d["snapshot"].(map[string]any)["environment"].(map[string]any)["id"] != env {
			t.Fatal(d)
		}
	}
	if created == "" || conflicts != 1 {
		t.Fatal("promotion was not unique", created, conflicts)
	}
	var evidence string
	if err := pool.QueryRow(ctx, "SELECT promotion_run_ids[1]::text FROM release_plans WHERE id=$1 AND cardinality(promotion_run_ids)=1", created).Scan(&evidence); err != nil || evidence != runID {
		t.Fatal(evidence, err)
	}
	review := readTargets(t, srv, owner, plans+"/"+created+"/reviews")
	if review["requireApproval"] != true || len(review["items"].([]any)) != 0 {
		t.Fatal(review)
	}
	var runs, logs int
	if err := pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM release_file_runs WHERE plan_id=$1::uuid),(SELECT count(*) FROM operation_logs WHERE action='project.plans.promoted' AND details->>'planId'=$1::text)", created).Scan(&runs, &logs); err != nil || runs != 0 || logs != 1 {
		t.Fatal(runs, logs, err)
	}
	destDetail := readTargets(t, srv, owner, plans+"/"+created)
	digest := destDetail["snapshotSha256"].(string)
	reviewPath := plans + "/" + created + "/reviews"
	reviewID := postID(t, srv, reviewPath, projectrelease.ReviewInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: digest, Reason: "promotion acceptance"}, owner)
	expect(t, call(t, srv.URL, "PUT", reviewPath+"/"+reviewID, projectrelease.ReviewDecision{Version: 1, SnapshotSHA256: digest, Decision: "approved", Note: "self approval"}, owner, origin), 403)

	// Changing the source environment policy invalidates its tested snapshot.
	policy := map[string]any{"configure": []string{}, "deploy": []string{uid}, "approve": []string{}, "operate": []string{}, "requireApproval": false}
	envID := snap["environment"].(map[string]any)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+envID+"/access-policy", map[string]any{"version": 1, "policy": policy}, owner, origin), 200)
	stale := request(in)
	expect(t, stale, 409)
	if object(t, stale)["reason"] != "promotion_unverified" {
		t.Fatal("unexpected stale-plan rejection", string(stale.body))
	}

	// A second target without a successful receipt blocks the entire promotion.
	cred := postID(t, srv, "/api/admin/credentials", credInput("promotion-extra"), owner)
	second := postID(t, srv, "/api/admin/assets", assetInput("promotion-extra", cred, ""), owner)
	postID(t, srv, base+"/units/"+f.Unit+"/targets", map[string]any{"assetId": second, "version": 5}, owner)
	multi := in
	multi.PromotionSourcePlanID, multi.Name, multi.UnitID = "", "test-two-targets", f.Unit
	multi.UnitVersion, multi.EnvironmentVersion = 6, 2
	r := request(multi)
	expect(t, r, 200)
	sourcePlan := object(t, r)
	in.PromotionSourcePlanID = sourcePlan["id"].(string)
	run := f.Input
	run.IdempotencyKey, run.SnapshotSHA256 = uuid.NewString(), sourcePlan["snapshotSha256"].(string)
	one := postID(t, srv, plans+"/"+in.PromotionSourcePlanID+"/file-runs", run, owner)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+one+"/start", map[string]any{}, owner, origin), 204)
	expect(t, request(in), 409)
}
