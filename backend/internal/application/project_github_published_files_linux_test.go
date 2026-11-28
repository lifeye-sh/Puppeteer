package application

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectsource"
)

// Replay a real dispatch receipt in a fresh test schema after the original
// ephemeral acceptance DB was removed. The provider outcome, ZIP, unit plan,
// transfer and active target files must all be verified by the real APIs.
func TestProjectGitHubPublishedFiles(t *testing.T) {
	receipt := os.Getenv("NT_PDR_GITHUB_FILE_RECEIPT")
	if receipt == "" {
		t.Skip("authorized previous GitHub dispatch receipt required")
	}
	var sel projectsource.Selection
	if json.Unmarshal([]byte(receipt), &sel) != nil || sel.Validate("github") != nil || sel.BuildID == "" {
		t.Fatal("invalid real dispatch and artifact receipt")
	}
	token, e := io.ReadAll(io.LimitReader(os.Stdin, 16385))
	if e != nil || len(token) == 0 || len(token) > 16384 {
		t.Fatal("credential required on stdin")
	}
	defer clear(token)
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	a.config.VaultKey = make([]byte, 32)
	rand.Read(a.config.VaultKey)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "github-file-published")
	base := "/api/projects/" + f.Project
	r := call(t, srv.URL, "GET", base+"/plans/"+f.Plan, nil, owner, origin)
	expect(t, r, 200)
	var old projectrelease.ReleasePlanDetail
	decodeTest(t, r.body, &old)
	secret := postID(t, srv, base+"/secrets", projectrelease.SecretInput{Name: "GITHUB_BUILD", Value: strings.TrimSpace(string(token))}, owner)
	tag := os.Getenv("NT_PDR_GITHUB_LIVE_TAG")
	source := postID(t, srv, base+"/sources", projectrelease.SourceInput{Name: "verified GitHub release", Kind: "github", Repository: sel.Repository, WorkflowFile: "nt-release.yml", WorkflowTag: tag, Endpoint: "https://api.github.com", ComponentID: old.Snapshot.Component.ID, SecretID: secret, SecretVersion: 1}, owner)
	conn, e := projectsource.NewGitHubBuild(sel.Repository, "nt-release.yml", tag, sel.CommitSHA, "", strings.TrimSpace(string(token)))
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	if e = conn.CheckBuildJob(t.Context(), ""); e != nil || conn.WorkflowSHA != sel.WorkflowSHA {
		t.Fatal("immutable workflow preflight", e)
	}
	var actor string
	if e = pool.QueryRow(t.Context(), "SELECT owner_id FROM release_projects WHERE id=$1", f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	// Restore only a pending dispatch and its original correlation identifiers.
	// The actual remote state is re-established through the refresh endpoint.
	if _, e = pool.Exec(t.Context(), `INSERT INTO release_build_runs(id,project_id,source_id,source_version,actor_id,idempotency_key,commit_sha,workflow_sha,queue_id,state) VALUES($1,$2,$3,1,$4,$5,$6,$7,$8,'queued')`, sel.BuildID, f.Project, source, actor, uuid.NewString(), sel.CommitSHA, sel.WorkflowSHA, sel.RunID); e != nil {
		t.Fatal(e)
	}
	r = call(t, srv.URL, "POST", base+"/build-runs/"+sel.BuildID+"/refresh", map[string]any{}, owner, origin)
	expect(t, r, 200)
	if object(t, r)["state"] != "succeeded" {
		t.Fatal("GitHub did not confirm the original build")
	}
	in := projectrelease.SourceImportInput{SourceVersion: 1, IdempotencyKey: uuid.NewString(), Version: "github-verified", TargetOS: "linux", TargetArch: "amd64", Selection: sel}
	artifact := postID(t, srv, base+"/sources/"+source+"/imports", in, owner)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+f.Unit+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: sel.SHA256, Version: old.Snapshot.Unit.Version}, owner, origin), 204)
	r = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "github-verified", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: sel.SHA256}}}, owner, origin)
	expect(t, r, 200)
	ver := object(t, r)
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "github-files", UnitID: f.Unit, ReleaseVersionID: ver["id"].(string), ManifestSHA256: ver["manifestSha256"].(string), UnitVersion: old.Snapshot.Unit.Version + 1, ComponentVersion: old.Snapshot.Component.Version, EnvironmentVersion: old.Snapshot.Environment.Version}, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	run := postID(t, srv, base+"/plans/"+plan["id"].(string)+"/file-runs", projectrelease.FileRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}, owner)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+run+"/start", map[string]any{}, owner, origin), 204)
	archive := call(t, srv.URL, "GET", base+"/artifacts/"+artifact+"/download", nil, owner, origin)
	expect(t, archive, 200)
	active, e := os.OpenRoot(filepath.Join(f.Directory, "current"))
	if e != nil {
		t.Fatal(e)
	}
	defer active.Close()
	info, e := artifactzip.Walk(t.Context(), archive.body, func(entry artifactzip.Entry, src io.Reader) error {
		if entry.Directory {
			return nil
		}
		published, e := active.ReadFile(filepath.FromSlash(entry.Path))
		if e != nil {
			return e
		}
		original, e := io.ReadAll(src)
		if e != nil {
			return e
		}
		if !bytes.Equal(original, published) {
			t.Fatalf("activated file mismatch: %s", entry.Path)
		}
		return nil
	})
	if e != nil || info.SHA256 != sel.SHA256 {
		t.Fatal("activated artifact verification failed", e)
	}
	t.Logf("GitHub run=%d artifact=%d sha256=%s -> imported=%s version=%s plan=%s fileRun=%s verified %d active files (%d bytes expanded)", sel.RunID, sel.ArtifactID, info.SHA256, artifact, ver["id"], plan["id"], run, info.FileCount, info.ExpandedSize)
}
