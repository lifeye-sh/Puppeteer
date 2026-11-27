package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/authorization"
	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectWindowsInstallerDefinition(t *testing.T) {
	pool, _, server := r02Server(t, false)
	owner := loginAs(t, server, "accept-admin")
	project, _, asset, environment, _, original, _ := windowsPlanFixture(t, server, owner, false)
	base := "/api/projects/" + project
	originalID := original["id"].(string)
	endpoint := func(planID, assetID string) string {
		return base + "/plans/" + planID + "/windows-installer-definition?assetId=" + assetID
	}
	expect(t, call(t, server.URL, "GET", endpoint(originalID, asset), nil, owner, origin), 409)
	snapshot := original["snapshot"].(map[string]any)
	component := snapshot["artifact"].(map[string]any)["componentId"].(string)
	artifact := snapshot["artifact"].(map[string]any)
	input := unitInput(component, environment)
	input["slug"], input["mode"], input["targetOS"] = "installer", "files", "windows"
	unit := postID(t, server, base+"/units", input, owner)
	path := base + "/units/" + unit
	runtime := &projectrelease.RuntimeConfig{Health: projectrelease.HealthConfig{Kind: "none"}, Deployment: &projectrelease.DeploymentConfig{Directory: `C:\packages\fixture`, RetainVersions: 2}}
	expect(t, call(t, server.URL, "PUT", path+"/runtime", projectrelease.RuntimeInput{Version: 1, Config: runtime}, owner, origin), 204)
	expect(t, call(t, server.URL, "PUT", path+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact["artifactId"].(string), SHA256: artifact["sha256"].(string), Version: 2}, owner, origin), 204)
	postID(t, server, path+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	created := call(t, server.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "installer-plan", UnitID: unit,
		ReleaseVersionID: snapshot["releaseVersionId"].(string), ManifestSHA256: snapshot["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 1}, owner, origin)
	expect(t, created, 200)
	plan := object(t, created)
	id := plan["id"].(string)
	assertRolloutListEligibility(t, server, owner, project, id, false)
	expect(t, call(t, server.URL, "POST", base+"/rollouts", projectrelease.RolloutInput{Name: "local installer", IdempotencyKey: uuid.NewString(), Steps: []projectrelease.RolloutStep{{PlanID: id}}, BatchSize: 1, TrafficMode: "downtime"}, owner, origin), 422)
	selected := endpoint(id, asset)
	expect(t, call(t, server.URL, "GET", selected, nil, nil, origin), 401)
	expect(t, call(t, server.URL, "GET", endpoint(id, uuid.NewString()), nil, owner, origin), 422)
	got := call(t, server.URL, "GET", selected, nil, owner, origin)
	expect(t, got, 200)
	var definition windowsInstallerDefinition
	decoder := json.NewDecoder(bytes.NewReader(got.body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&definition); err != nil {
		t.Fatal(err)
	}
	if definition.Format != "nt-windows-installer-v1" || definition.PlanID != id || definition.ProjectID != project ||
		definition.AssetID != asset || definition.ArtifactSHA256 != artifact["sha256"] || definition.UnitID != unit ||
		definition.SnapshotSHA256 != plan["snapshotSha256"] || time.Until(definition.ExpiresAt) <= 0 || time.Until(definition.ExpiresAt) > 15*time.Minute {
		t.Fatalf("incorrect frozen export: %+v", definition)
	}
	checks := base + "/plans/" + id + "/windows-installer-observations"
	if !bytes.HasSuffix(got.body, []byte("\n")) || bytes.HasPrefix(got.body, []byte{0xef, 0xbb, 0xbf}) || bytes.ContainsRune(got.body, '\r') {
		t.Fatal("unexpected definition encoding")
	}
	hash := sha256.Sum256(got.body)
	sha := hex.EncodeToString(hash[:])
	code := int32(3010)
	j := installerJournal{PlanID: id, AssetID: asset, Snapshot: definition.SnapshotSHA256, Definition: sha, Policy: sha, Artifact: definition.ArtifactSHA256, Product: "accounting", Scope: "machine", Action: "install", Expected: "2.0", Boot: "638900000000000000", State: "reboot_pending", ExitCode: &code, UpdatedAt: time.Now().UTC()}
	post := func(v any, want int) map[string]any {
		t.Helper()
		r := call(t, server.URL, "POST", checks, v, owner, origin)
		expect(t, r, want)
		if want == 200 {
			return object(t, r)
		}
		return nil
	}
	other := j
	other.AssetID = uuid.NewString()
	post(other, 409)
	j.Definition = strings.ToUpper(j.Definition)
	j.Policy = strings.ToUpper(j.Policy)
	// PowerShell DateTimeOffset.ToString("o") emits seven fractional digits
	// and may use the +00:00 suffix. Import the JSON representation directly.
	rawJournal, _ := json.Marshal(j)
	var psJournal map[string]any
	if err := json.Unmarshal(rawJournal, &psJournal); err != nil {
		t.Fatal(err)
	}
	psJournal["updatedAt"] = j.UpdatedAt.Format("2006-01-02T15:04:05.0000000-07:00")
	first := post(psJournal, 200)
	if first["source"] != "operator_import" || post(j, 200)["version"] != float64(1) {
		t.Fatal("duplicate import")
	}
	if _, err := pool.Exec(context.Background(), `UPDATE release_installer_definitions SET expires_at=clock_timestamp()-interval '1 second' WHERE digest=$1`, sha); err != nil {
		t.Fatal(err)
	}
	other = j
	other.Product = "another-product"
	post(other, 409)
	other = j
	other.Policy = definition.SnapshotSHA256
	post(other, 409)
	requested := j.UpdatedAt.Add(time.Second)
	j.RebootRequestedAt = &requested
	j.UpdatedAt = requested.Add(time.Millisecond)
	if v := post(j, 200); v["version"] != float64(2) {
		t.Fatal("maintenance reboot update", v)
	}
	version := "2.0.0.0"
	j.State = "succeeded"
	j.Detected = &version
	j.UpdatedAt = j.UpdatedAt.Add(time.Second)
	if v := post(j, 200); v["id"] != first["id"] || v["version"] != float64(3) {
		t.Fatal("post reboot result", v)
	}
	post(j, 200)
	other = j
	other.State = "running"
	other.ExitCode = nil
	other.RebootRequestedAt = nil
	other.UpdatedAt = j.UpdatedAt.Add(time.Second)
	post(other, 409)
	list := readTargets(t, server, owner, checks)
	if len(list["items"].([]any)) != 1 {
		t.Fatal("unexpected observations")
	}
	t.Run("manual handoff", func(t *testing.T) {
		testManualInstallerHandoff(t, server, owner, selected, checks)
	})
	var uid string
	if err := pool.QueryRow(context.Background(), "SELECT owner_id FROM release_projects WHERE id=$1", project).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	policy := authorization.PolicyDocument{Name: "installer target revoked", Enabled: true, UserIDs: []string{uid}, Actions: map[string]bool{"connect": false}, Timezone: "UTC", Mode: "blacklist"}
	pid := postID(t, server, "/api/admin/policies/strategy", policy, owner)
	expect(t, call(t, server.URL, "GET", checks, nil, owner, origin), 403)
	post(j, 403)
	expect(t, call(t, server.URL, "DELETE", "/api/admin/policies/strategy/"+pid+"?version=1", nil, owner, origin), 204)
	runtime.Deployment.RetainVersions++
	expect(t, call(t, server.URL, "PUT", path+"/runtime", projectrelease.RuntimeInput{Version: 4, Config: runtime}, owner, origin), 204)
	expect(t, call(t, server.URL, "GET", selected, nil, owner, origin), 409)
}
