//go:build linux

package application

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectPlanDriftRequiresCurrentBoundReceipt(t *testing.T) {
	f := newPlanScheduleFixture(t)
	report := func(plan string) map[string]any {
		t.Helper()
		d := readTargets(t, f.srv, f.owner, f.base+"/plans/"+plan+"/drift")
		return d["targets"].([]any)[0].(map[string]any)
	}
	if before := report(f.file.Plan); before["status"] != "unverified" || before["runId"] != nil {
		t.Fatal(before)
	}
	initial := f.success(t)
	verified := report(f.file.Plan)
	if verified["status"] != "matching" || verified["runId"] != initial || verified["actualSha256"] == nil {
		t.Fatal(verified)
	}
	f.exec(t, "UPDATE release_file_instances SET quarantined=true WHERE unit_id=$1 AND asset_id=$2", f.file.Unit, f.file.Asset)
	if busy := report(f.file.Plan); busy["status"] != "unverified" || busy["actualSha256"] != nil {
		t.Fatal(busy)
	}
	f.exec(t, "UPDATE release_file_instances SET quarantined=false WHERE unit_id=$1 AND asset_id=$2", f.file.Unit, f.file.Asset)
	p := readTargets(t, f.srv, f.owner, f.base+"/plans/"+f.file.Plan)
	snap := p["snapshot"].(map[string]any)
	r := call(t, f.srv.URL, "POST", f.base+"/plans", projectrelease.ReleasePlanInput{Name: "followup", UnitID: f.file.Unit, UnitVersion: 5, ComponentVersion: 1, EnvironmentVersion: 1, ManifestSHA256: snap["manifestSha256"].(string), ReleaseVersionID: p["releaseVersionId"].(string)}, f.owner, origin)
	expect(t, r, 200)
	follow := object(t, r)
	next := follow["id"].(string)
	in := f.file.Input
	in.IdempotencyKey = uuid.NewString()
	in.SnapshotSHA256 = follow["snapshotSha256"].(string)
	run := postID(t, f.srv, f.base+"/plans/"+next+"/file-runs", in, f.owner)
	if busy := report(f.file.Plan); busy["status"] != "unverified" {
		t.Fatal(busy)
	}
	expect(t, call(t, f.srv.URL, "POST", f.base+"/file-runs/"+run+"/start", map[string]any{}, f.owner, origin), 204)
	old := report(f.file.Plan)
	if old["status"] != "superseded" || old["sourcePlanId"] != next || old["runId"] != run {
		t.Fatal(old)
	}
	if current := report(next); current["status"] != "matching" {
		t.Fatal(current)
	}
	var count int
	if err := f.pool.QueryRow(context.Background(), "SELECT count(*) FROM release_file_runs WHERE project_id=$1", f.file.Project).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	if classifyArtifactDrift(next, next, "expected", "rolled-back", "failed", false) != "drifted" || classifyArtifactDrift(next, f.file.Plan, "expected", "old", "succeeded", false) != "not_deployed" {
		t.Fatal("misclassified rollback")
	}
}
