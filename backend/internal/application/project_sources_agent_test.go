//go:build linux

package application

import (
	"encoding/json"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectsource"
	"strconv"
	"testing"
)

func TestProjectJenkinsImportToAgentFiles(t *testing.T) {
	token := os.Getenv("NT_PDR_JENKINS_TOKEN")
	if token == "" {
		t.Skip("isolated Jenkins credential not configured")
	}
	number, err := strconv.ParseInt(os.Getenv("NT_PDR_JENKINS_BUILD"), 10, 64)
	if err != nil {
		t.Fatal("invalid lab build number")
	}
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "jenkins-files")
	a.config.ProjectJenkinsEndpoints = []string{"http://jenkins-real:8080"}
	base := "/api/projects/" + f.Project
	r := call(t, srv.URL, "GET", base+"/plans/"+f.Plan, nil, owner, origin)
	expect(t, r, 200)
	var old projectrelease.ReleasePlanDetail
	if err = json.Unmarshal(r.body, &old); err != nil {
		t.Fatal(err)
	}
	r = call(t, srv.URL, "POST", base+"/secrets", projectrelease.SecretInput{Name: "JENKINS_LAB", Value: token}, owner, origin)
	expect(t, r, 200)
	sourceInput := projectrelease.SourceInput{Name: "lab build", ComponentID: old.Snapshot.Component.ID, Kind: "jenkins", Endpoint: "http://jenkins-real:8080", Job: "pdr-sample", Username: "pdr-lab", SecretID: object(t, r)["id"].(string), SecretVersion: 1}
	r = call(t, srv.URL, "POST", base+"/sources", sourceInput, owner, origin)
	expect(t, r, 200)
	sourceID := object(t, r)["id"].(string)
	sha := os.Getenv("NT_PDR_JENKINS_SHA256")
	importInput := projectrelease.SourceImportInput{IdempotencyKey: uuid.NewString(), SourceVersion: 1, Version: "jenkins-v1", TargetOS: "linux", TargetArch: "amd64", Selection: projectsource.Selection{Job: "pdr-sample", RunID: number, ArtifactPath: "app.zip", SHA256: sha}}
	r = call(t, srv.URL, "POST", base+"/sources/"+sourceID+"/imports", importInput, owner, origin)
	expect(t, r, 200)
	artifact := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+f.Unit+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: sha, Version: old.Snapshot.Unit.Version}, owner, origin), 204)
	r = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "jenkins-v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: sha}}}, owner, origin)
	expect(t, r, 200)
	version := object(t, r)
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "jenkins-files", UnitID: f.Unit, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string), UnitVersion: old.Snapshot.Unit.Version + 1, ComponentVersion: old.Snapshot.Component.Version, EnvironmentVersion: old.Snapshot.Environment.Version}, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	r = call(t, srv.URL, "POST", base+"/plans/"+plan["id"].(string)+"/file-runs", projectrelease.FileRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}, owner, origin)
	expect(t, r, 200)
	runID := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+runID+"/start", map[string]any{}, owner, origin), 204)
	content, err := os.ReadFile(filepath.Join(f.Directory, "current", "sample", "index.html"))
	if err != nil || string(content) != "<h1>PDR fixture v1</h1>\n" {
		t.Fatal("imported payload not activated", err)
	}
	r = call(t, srv.URL, "GET", base+"/sources/"+sourceID+"/imports?page=1", nil, owner, origin)
	expect(t, r, 200)
	if object(t, r)["total"] != float64(1) {
		t.Fatal("import provenance missing")
	}
}
