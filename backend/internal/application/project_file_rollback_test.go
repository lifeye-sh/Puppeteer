//go:build linux

package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/modules/projectrelease"
	"testing"
)

func TestProjectFileRollbackFreshPlanAndAgent(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "file-rollback")
	base := "/api/projects/" + f.Project
	deploy := func(plan, sha string) string {
		t.Helper()
		in := projectrelease.FileRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: sha, AssetID: f.Asset}
		r := call(t, srv.URL, "POST", base+"/plans/"+plan+"/file-runs", in, owner, origin)
		expect(t, r, 200)
		id := object(t, r)["id"].(string)
		expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 204)
		return id
	}
	oldRun := deploy(f.Plan, f.Input.SnapshotSHA256)
	rollbackPath := base + "/file-runs/" + oldRun + "/rollback-plan"
	expect(t, call(t, srv.URL, "GET", rollbackPath, nil, owner, origin), 409)
	oldData, e := os.ReadFile(filepath.Join(f.Directory, "current", "index.html"))
	if e != nil {
		t.Fatal(e)
	}
	cfg := configProject(t, srv.URL, owner, f.Project)
	unit := cfg["units"].([]any)[0].(map[string]any)
	component := unit["componentId"].(string)
	data := projectZIP(t, "second.html")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: component, Version: "v2", TargetOS: "linux", TargetArch: "amd64", SHA256: sha}, data)
	expect(t, r, 200)
	artifact := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+f.Unit+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: sha, Version: 5}, owner, origin), 204)
	r = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "v2", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: sha}}}, owner, origin)
	expect(t, r, 200)
	version := object(t, r)
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "v2-plan", UnitID: f.Unit, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string), UnitVersion: 6, ComponentVersion: 1, EnvironmentVersion: 1}, owner, origin)
	expect(t, r, 200)
	v2plan := object(t, r)
	newRun := deploy(v2plan["id"].(string), v2plan["snapshotSha256"].(string))
	if _, e = os.Stat(filepath.Join(f.Directory, "current", "second.html")); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", base+"/file-runs/"+newRun+"/rollback-plan", nil, owner, origin), 409)
	r = call(t, srv.URL, "GET", rollbackPath, nil, owner, origin)
	expect(t, r, 200)
	preview := object(t, r)
	if preview["currentRevision"] != float64(2) || preview["sourceRevision"] != float64(1) || preview["unitVersion"] != float64(6) {
		t.Fatal("rollback preview", string(r.body))
	}
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "rollback-viewer", "permissions": []string{"project.manage"}}, owner)
	postID(t, srv, "/api/admin/users", userInput("rollback-viewer", []string{role}, nil), owner)
	viewer := loginAs(t, srv, "rollback-viewer")
	addProjectMember(t, srv, owner, f.Project, "rollback-viewer", "viewer")
	expect(t, call(t, srv.URL, "GET", rollbackPath, nil, viewer, origin), 403)
	in := projectrelease.FileRollbackInput{IdempotencyKey: uuid.NewString(), UnitVersion: 6}
	expect(t, call(t, srv.URL, "POST", rollbackPath, in, viewer, origin), 403)
	ctx := context.Background()
	if _, e = pool.Exec(ctx, `CREATE FUNCTION reject_rollback_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.files.rollback_prepared' THEN RAISE EXCEPTION 'fixture rollback audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_rollback_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_rollback_audit();`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", rollbackPath, in, owner, origin), 503)
	var currentArtifact string
	var unitVersion int64
	if e = pool.QueryRow(ctx, "SELECT artifact_id,version FROM release_units WHERE id=$1", f.Unit).Scan(&currentArtifact, &unitVersion); e != nil || currentArtifact != artifact || unitVersion != 6 {
		t.Fatal("configuration not rolled back with audit", e)
	}
	var count int
	if e = pool.QueryRow(ctx, "SELECT count(*) FROM release_plans WHERE rollback_run_id=$1", oldRun).Scan(&count); e != nil || count != 0 {
		t.Fatal("rollback plan audit atomicity", e)
	}
	if _, e = pool.Exec(ctx, "DROP TRIGGER reject_rollback_audit ON operation_logs"); e != nil {
		t.Fatal(e)
	}
	r = call(t, srv.URL, "POST", rollbackPath, in, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	again := call(t, srv.URL, "POST", rollbackPath, in, owner, origin)
	expect(t, again, 200)
	if object(t, again)["id"] != plan["id"] {
		t.Fatal("rollback idempotency")
	}
	changed := in
	changed.UnitVersion = 7
	expect(t, call(t, srv.URL, "POST", rollbackPath, changed, owner, origin), 409)
	if _, e = os.Stat(filepath.Join(f.Directory, "current", "second.html")); e != nil {
		t.Fatal("preparing rollback touched asset", e)
	}
	if plan["configurationChanged"] != false {
		t.Fatal("new rollback plan already drifted")
	}
	rollbackRun := deploy(plan["id"].(string), plan["snapshotSha256"].(string))
	restored, e := os.ReadFile(filepath.Join(f.Directory, "current", "index.html"))
	if e != nil || string(restored) != string(oldData) {
		t.Fatal("actual file rollback failed", e)
	}
	if _, e = os.Stat(filepath.Join(f.Directory, "current", "second.html")); !os.IsNotExist(e) {
		t.Fatal("v2 payload still current", e)
	}
	r = call(t, srv.URL, "GET", base+"/file-runs/"+rollbackRun, nil, owner, origin)
	expect(t, r, 200)
	if object(t, r)["revision"] != float64(3) {
		t.Fatal("rollback did not advance revision")
	}
	if e = pool.QueryRow(ctx, "SELECT count(*) FROM release_plans WHERE rollback_run_id=$1", oldRun).Scan(&count); e != nil || count != 1 {
		t.Fatal("rollback history lost", e)
	}
	// Restored instances may not be used as rollback evidence before reconciliation.
	if _, e = pool.Exec(ctx, "UPDATE release_file_instances SET quarantined=true WHERE unit_id=$1", f.Unit); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", rollbackPath, nil, owner, origin), 409)
}
