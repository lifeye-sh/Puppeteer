package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"testing"
)

func windowsPlanFixture(t *testing.T, srv *httptest.Server, owner *http.Cookie, withVariables bool) (string, string, string, string, string, map[string]any, *projectrelease.RuntimeConfig) {
	t.Helper()
	p := postID(t, srv, "/api/projects", map[string]any{"slug": "windows-compatibility", "name": "Windows"}, owner)
	base := "/api/projects/" + p
	c := postID(t, srv, base+"/components", componentInput(), owner)
	e := postID(t, srv, base+"/environments", environmentInput(), owner)
	unit := unitInput(c, e)
	unit["mode"] = "windows-service"
	unit["targetOS"] = "windows"
	u := postID(t, srv, base+"/units", unit, owner)
	data := projectZIP(t, "app.exe")
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	result := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: c, Version: "1.0.0", TargetOS: "windows", TargetArch: "amd64", SHA256: digest}, data)
	expect(t, result, 200)
	artifact := object(t, result)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: digest, Version: 1}, owner, origin), 204)
	config := &projectrelease.RuntimeConfig{Process: &projectrelease.ProcessConfig{Executable: `C:\apps\orders\app.exe`, WorkingDirectory: `C:\apps\orders`, Arguments: []string{"PRIVATE_WINDOWS_ARGUMENT"}, StartTimeoutSeconds: 30, StopTimeoutSeconds: 10}, Health: projectrelease.HealthConfig{Kind: "tcp", Port: 8080, TimeoutSeconds: 1, IntervalSeconds: 1, Attempts: 1}, Deployment: &projectrelease.DeploymentConfig{Directory: `C:\apps\orders`, RetainVersions: 3, WindowsService: &projectrelease.WindowsServiceConfig{Hosting: "wrapper", MaxProcesses: 16, Name: "orders", DisplayName: "Next Terminal orders", Account: "LocalService", StartMode: "manual"}}}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 2, Config: config}, owner, origin), 204)
	cred := postID(t, srv, "/api/admin/credentials", credInput("windows-plan"), owner)
	asset := postID(t, srv, "/api/admin/assets", assetInput("WINDOWS_PRIVATE_ASSET", cred, ""), owner)
	postID(t, srv, base+"/units/"+u+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	v := object(t, call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: digest}}}, owner, origin))
	var envVersion int64 = 1
	if withVariables {
		secret := postID(t, srv, base+"/secrets", map[string]any{"name": "APP_PASSWORD", "value": "WINDOWS_PRIVATE_SECRET"}, owner)
		expect(t, call(t, srv.URL, "PUT", base+"/environments/"+e+"/variables", map[string]any{"version": 1, "items": []any{map[string]any{"name": "APP_PASSWORD", "secretId": secret, "secretVersion": 1}}}, owner, origin), 204)
		expect(t, call(t, srv.URL, "PUT", base+"/secrets/"+secret, map[string]any{"version": 1, "value": "NEW_SECRET"}, owner, origin), 200)
		envVersion = 2
	}
	plan := object(t, call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "windows-plan", UnitID: u, ReleaseVersionID: v["id"].(string), ManifestSHA256: v["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: envVersion}, owner, origin))
	return p, u, asset, e, cred, plan, config
}

func TestProjectWindowsPlanCompatibilityAuthorizationAndAudit(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, u, asset, e, cred, plan, config := windowsPlanFixture(t, srv, owner, false)
	base := "/api/projects/" + p
	path := base + "/plans/" + plan["id"].(string) + "/windows-compatibility"
	in := map[string]any{"assetId": asset, "snapshotSha256": plan["snapshotSha256"]}
	expect(t, call(t, srv.URL, "POST", path, in, nil, origin), 401)
	expect(t, call(t, srv.URL, "POST", path, in, owner, "https://foreign.invalid"), 403)
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "windows-plan-view", "permissions": []string{"project.manage"}}, owner)
	for _, name := range []string{"windows-plan-viewer", "windows-plan-outside"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	viewer := loginAs(t, srv, "windows-plan-viewer")
	outside := loginAs(t, srv, "windows-plan-outside")
	addProjectMember(t, srv, owner, p, "windows-plan-viewer", "viewer")
	expect(t, call(t, srv.URL, "POST", path, in, viewer, origin), 403)
	expect(t, call(t, srv.URL, "POST", path, in, outside, origin), 404)
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"assetId": uuid.NewString(), "snapshotSha256": plan["snapshotSha256"]}, owner, origin), 422)
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"assetId": asset, "snapshotSha256": strings.Repeat("0", 64)}, owner, origin), 409)
	result := call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, result, 200)
	var report projectrelease.WindowsPlanCompatibility
	decodeTest(t, result.body, &report)
	if report.Compatible || report.CanDeploy || report.CheckedAt.IsZero() {
		t.Fatal("offline capability invented", report)
	}
	for _, marker := range []string{"PRIVATE_WINDOWS_ARGUMENT", "WINDOWS_PRIVATE_ASSET", cred, asset} {
		if strings.Contains(string(result.body), marker) {
			t.Fatal("private target/configuration leak")
		}
	}
	var reservations, events int
	ctx := context.Background()
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM release_asset_reservations`).Scan(&reservations); err != nil || reservations != 0 {
		t.Fatal("inspection reserved an asset", reservations, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM operation_logs WHERE action='project.windows.compatibility_checked'`).Scan(&events); err != nil || events != 1 {
		t.Fatal(events, err)
	}
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_windows_check_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.windows.compatibility_checked' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_windows_check_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_windows_check_audit();`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", path, in, owner, origin), 503)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM operation_logs WHERE action='project.windows.compatibility_checked'`).Scan(&events); err != nil || events != 1 {
		t.Fatal("failed audit committed an inspection", events, err)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER reject_windows_check_audit ON operation_logs`); err != nil {
		t.Fatal(err)
	}
	// Configuration drift is reported against the immutable old snapshot.
	config.Process.Arguments = []string{"CHANGED"}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 4, Config: config}, owner, origin), 204)
	result = call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, result, 200)
	decodeTest(t, result.body, &report)
	if report.Checks[0].Passed {
		t.Fatal("stale configuration was accepted")
	}
	// Project membership and delegated deploy permission do not grant asset access.
	editorID := postID(t, srv, "/api/admin/users", userInput("windows-plan-editor", []string{role}, nil), owner)
	editor := loginAs(t, srv, "windows-plan-editor")
	addProjectMember(t, srv, owner, p, "windows-plan-editor", "maintainer")
	policy := projectrelease.EnvironmentPolicyInput{Version: 1, Policy: &projectrelease.EnvironmentPolicy{Configure: []string{}, Deploy: []string{editorID}, Approve: []string{}, Operate: []string{}}}
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+e+"/access-policy", policy, owner, origin), 200)
	expect(t, call(t, srv.URL, "POST", path, in, editor, origin), 403)
}
