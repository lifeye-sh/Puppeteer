//go:build linux

package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"os"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"testing"
	"time"
)

type fileFixtureData struct {
	Project, Unit, Asset, Actor, Plan, Directory string
	Input                                        projectrelease.FileRunInput
	Agent                                        agent.Config
}

func fileRunFixture(t *testing.T, a *App, srv *httptest.Server, owner *http.Cookie, slug string) fileFixtureData {
	return fileOrComposeRunFixture(t, a, srv, owner, slug, nil)
}

type composeFixtureFactory func(*testing.T, string, string) (projectcompose.Config, *projectcompose.Client, []byte, projectrelease.HealthConfig)

func fileOrComposeRunFixture(t *testing.T, a *App, srv *httptest.Server, owner *http.Cookie, slug string, compose composeFixtureFactory) fileFixtureData {
	return releaseFileFixture(t, a, srv, owner, slug, compose, nil)
}
func releaseFileFixture(t *testing.T, a *App, srv *httptest.Server, owner *http.Cookie, slug string, compose composeFixtureFactory, data []byte) fileFixtureData {
	t.Helper()
	ctx := context.Background()
	p, u := targetFixture(t, srv, owner, slug)
	base := "/api/projects/" + p
	cfg := configProject(t, srv.URL, owner, p)
	unit := cfg["units"].([]any)[0].(map[string]any)
	component, environment := unit["componentId"].(string), unit["environmentId"].(string)
	in := unitInput(component, environment)
	in["mode"] = "files"
	if compose != nil {
		in["mode"] = "docker-compose"
	}
	in["version"] = 1
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u, in, owner, origin), 200)
	directory := t.TempDir()
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	runtime := &projectrelease.RuntimeConfig{Health: projectrelease.HealthConfig{Kind: "none"}, Deployment: &projectrelease.DeploymentConfig{Directory: directory, RetainVersions: 3}}
	var client *projectcompose.Client
	if data == nil && compose == nil {
		data = projectZIP(t, "index.html")
	}
	if compose != nil {
		var cfg projectcompose.Config
		cfg, client, data, runtime.Health = compose(t, p, u)
		runtime.Deployment.Compose = &cfg
	}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 2, Config: runtime}, owner, origin), 204)
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: component, Version: "v1", TargetOS: "linux", TargetArch: "amd64", SHA256: sha}, data)
	expect(t, r, 200)
	artifact := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: sha, Version: 3}, owner, origin), 204)
	cred := postID(t, srv, "/api/admin/credentials", credInput(slug), owner)
	asset := postID(t, srv, "/api/admin/assets", assetInput(slug, cred, ""), owner)
	postID(t, srv, base+"/units/"+u+"/targets", map[string]any{"assetId": asset, "version": 4}, owner)
	r = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: sha}}}, owner, origin)
	expect(t, r, 200)
	version := object(t, r)
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "file-plan", UnitID: u, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string), UnitVersion: 5, ComponentVersion: 1, EnvironmentVersion: 1}, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	var actor string
	if err := a.db.Row(ctx, "SELECT owner_id FROM release_projects WHERE id=$1", p).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	c := enrolledProbeAgent(t, srv, owner)
	c.ProbeAssetID = asset
	c.FileUnits = []agent.FileUnit{{ProjectID: p, UnitID: u, Root: directory, Compose: client}}
	if err := a.bindAgentProbe(ctx, actor, c.AgentID, asset, 1, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := agent.InitFileUnits(ctx, c); err != nil {
		t.Fatal(err)
	}
	startProbeAgent(t, c)
	return fileFixtureData{Project: p, Unit: u, Asset: asset, Actor: actor, Plan: plan["id"].(string), Directory: directory, Agent: c, Input: projectrelease.FileRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: asset}}
}
func TestProjectFileRunsCompleteAndUnknown(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "file-runs")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	path := base + "/plans/" + f.Plan + "/file-runs"
	r := call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	duplicate := call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, duplicate, 200)
	if object(t, duplicate)["id"] != id {
		t.Fatal("duplicate run")
	}
	next := f.Input
	next.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", path, next, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 204)
	r = call(t, srv.URL, "GET", base+"/file-runs/"+id, nil, owner, origin)
	expect(t, r, 200)
	view := object(t, r)
	if view["state"] != "succeeded" || view["revision"] != float64(1) || len(view["events"].([]any)) != 3 {
		t.Fatal(view)
	}
	for _, secret := range []string{"claimToken", "requestId", "runnerId", "leaseEpoch", f.Agent.DeviceKey} {
		if strings.Contains(string(r.body), secret) {
			t.Fatal("internal binding leaked")
		}
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 409)
	r = call(t, srv.URL, "POST", path, next, owner, origin)
	expect(t, r, 200)
	second := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+second+"/start", map[string]any{}, owner, origin), 204)
	root, err := os.OpenRoot(f.Directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	local, err := projectfilejob.Inspect(ctx, root, projectfilejob.Owner{ProjectID: f.Project, UnitID: f.Unit, TargetID: f.Asset, RunnerID: f.Agent.AgentID})
	if err != nil || len(local.Records) != 2 || local.Records[1].Activation.Revision != 2 {
		t.Fatal(local, err)
	}
	// A committed dispatch without a confirmed receipt retains the asset lock.
	next.IdempotencyKey = uuid.NewString()
	r = call(t, srv.URL, "POST", path, next, owner, origin)
	expect(t, r, 200)
	third := object(t, r)["id"].(string)
	target, err := a.connectivity.ResolveAgentFiles(ctx, f.Asset, f.Project, f.Unit)
	if err != nil {
		t.Fatal(err)
	}
	store := a.projectFileStore("", "fixture")
	authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	dispatch, err := store.Begin(ctx, f.Actor, f.Project, third, fileTarget(target), authorize)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Lost(ctx, f.Project, third, dispatch.ClaimToken); err != nil {
		t.Fatal(err)
	}
	clear(dispatch.Artifact)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+third+"/start", map[string]any{}, owner, origin), 409)
	next.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", path, next, owner, origin), 409)
	r = call(t, srv.URL, "GET", base+"/file-runs/"+third, nil, owner, origin)
	expect(t, r, 200)
	if object(t, r)["state"] != "unknown" {
		t.Fatal(string(r.body))
	}
}
func TestProjectFileRunsAuditExpiryAndRestore(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02ServerWithPool(t, false, releaseClockSkewPool(t))
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "file-run-recovery")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	path := base + "/plans/" + f.Plan + "/file-runs"
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_file_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.files.queued' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_file_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_file_audit();`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", path, f.Input, owner, origin), 503)
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM release_file_runs").Scan(&count); err != nil || count != 0 {
		t.Fatal("audit rollback", count, err)
	}
	if _, err := pool.Exec(ctx, "DROP TRIGGER reject_file_audit ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	r := call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	if _, err := pool.Exec(ctx, "UPDATE release_file_runs SET queue_until=pg_catalog.clock_timestamp()+interval '0.5 second' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if readTargets(t, srv, owner, base+"/file-runs/"+id)["canStart"] != false {
		t.Fatal("queue history used execution clock")
	}
	store := a.projectFileStore("", "fixture")
	if err := store.ExpireBatch(ctx); err != nil {
		t.Fatal(err)
	}
	r = call(t, srv.URL, "GET", base+"/file-runs/"+id, nil, owner, origin)
	expect(t, r, 200)
	if object(t, r)["state"] != "cancelled" {
		t.Fatal(string(r.body))
	}
	f.Input.IdempotencyKey = uuid.NewString()
	r = call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, r, 200)
	id = object(t, r)["id"].(string)
	target, err := a.connectivity.ResolveAgentFiles(ctx, f.Asset, f.Project, f.Unit)
	if err != nil {
		t.Fatal(err)
	}
	authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	dispatch, err := store.Begin(ctx, f.Actor, f.Project, id, fileTarget(target), authorize)
	if err != nil {
		t.Fatal(err)
	}
	clear(dispatch.Artifact)
	q := dispatch.Request
	if q.IssuedAt.After(time.Now().UTC()) || q.IssuedAt.Nanosecond()%1000 != 0 {
		t.Fatal("database clock leaked into signed file lease")
	}
	setDeadline := func(delta time.Duration) {
		t.Helper()
		q.IssuedAt = time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute)
		q.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(delta)
		raw, _ := json.Marshal(q)
		digest, _ := q.Digest()
		if _, e := pool.Exec(ctx, "UPDATE release_file_runs SET request=$2,request_sha256=$3,started_at=$4,deadline=$5 WHERE id=$1", id, raw, digest, q.IssuedAt, q.Deadline); e != nil {
			t.Fatal(e)
		}
	}
	setDeadline(1500 * time.Millisecond)
	if out, e := store.ExpirePage(ctx, projectrelease.FileExpiryCursor{}); e != nil || out.Changed != 0 {
		t.Fatal("DB clock expired a live lease", out, e)
	}
	setReleaseDBClockOffset(t, pool, -2)
	setDeadline(-500 * time.Millisecond)
	if err = store.ExpireBatch(ctx); err != nil {
		t.Fatal(err)
	}
	run, err := store.Get(ctx, f.Actor, f.Project, id, authorize)
	if err != nil || run.State != projectrunner.Unknown {
		t.Fatal(run, err)
	}
	if err = a.db.Within(ctx, store.QuarantineRestore); err != nil {
		t.Fatal(err)
	}
	var quarantined bool
	if err = pool.QueryRow(ctx, "SELECT quarantined FROM release_file_instances WHERE unit_id=$1", f.Unit).Scan(&quarantined); err != nil || !quarantined {
		t.Fatal(quarantined, err)
	}
	f.Input.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", path, f.Input, owner, origin), 409)
}
