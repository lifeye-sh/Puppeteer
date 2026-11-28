//go:build linux

package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectenvironment"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strconv"
	"strings"
	"testing"
	"time"
)

type serviceFixtureData struct {
	Project, Unit, Asset, Actor, Plan, Directory string
	Input                                        projectrelease.ServiceRunInput
	Agent                                        agent.Config
}

const serviceFixtureSecret = "FIXED_SERVICE_SECRET_$%_中文_\"\\"
const serviceFixturePlain = " literal $HOME %n quoted \" \\ 中文 "

func serviceRunFixture(t *testing.T, a *App, srv *httptest.Server, owner *http.Cookie, slug string, withEnvironment ...bool) serviceFixtureData {
	t.Helper()
	return configuredServiceFixture(t, a, srv, owner, slug, len(withEnvironment) > 0 && withEnvironment[0], false, nil)
}
func configuredServiceFixture(t *testing.T, a *App, srv *httptest.Server, owner *http.Cookie, slug string, useEnvironment, bundle bool, language *systemdPilotApplication) serviceFixtureData {
	t.Helper()
	ctx := context.Background()
	p, u := targetFixture(t, srv, owner, slug)
	base := "/api/projects/" + p
	cfg := configProject(t, srv.URL, owner, p)
	unit := cfg["units"].([]any)[0].(map[string]any)
	component, environment := unit["componentId"].(string), unit["environmentId"].(string)
	in := unitInput(component, environment)
	in["mode"] = "systemd"
	in["version"] = 1
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u, in, owner, origin), 200)
	directory, err := os.MkdirTemp("/var/lib", "nt-pdr-service-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	if err := os.Chmod(directory, 0755); err != nil {
		t.Fatal(err)
	}
	private := t.TempDir()
	if err := os.Chmod(private, 0700); err != nil {
		t.Fatal(err)
	}
	runtime := &projectrelease.RuntimeConfig{Process: &projectrelease.ProcessConfig{Executable: "/usr/local/bin/python3", Arguments: []string{"-m", "http.server", "18751", "--bind", "127.0.0.1"}, WorkingDirectory: directory + "/current", StartTimeoutSeconds: 15, StopTimeoutSeconds: 10}, Health: projectrelease.HealthConfig{Kind: "http", Port: 18751, Path: "/", ExpectedStatus: 200, TimeoutSeconds: 1, IntervalSeconds: 1, Attempts: 10}, Deployment: &projectrelease.DeploymentConfig{Directory: directory, RetainVersions: 3, Systemd: &projectrelease.SystemdConfig{Name: "sample", User: "nobody", Group: "nogroup", Restart: "no", Enabled: false}}}
	var componentVersion int64 = 1
	var environmentVersion int64 = 1
	secret := ""
	entryName, entryContent := "index.html", "service fixture healthy"
	if useEnvironment {
		runtime.Deployment.RetainVersions = 1
		runtime.Deployment.Systemd.PersistentData = true
		secret = postID(t, srv, base+"/secrets", map[string]any{"name": "SERVICE_PASSWORD", "value": serviceFixtureSecret}, owner)
		expect(t, call(t, srv.URL, "PUT", base+"/environments/"+environment+"/variables", map[string]any{"version": 1, "items": []any{map[string]any{"name": "APP_LITERAL", "value": serviceFixturePlain}, map[string]any{"name": "APP_SECRET", "secretId": secret, "secretVersion": 1}}}, owner, origin), 204)
		environmentVersion = 2
		secretDigest := sha256.Sum256([]byte(serviceFixtureSecret))
		plainDigest := sha256.Sum256([]byte(serviceFixturePlain))
		entryName = "app.py"
		entryContent = fmt.Sprintf("import hashlib,os\nfrom pathlib import Path\ncounter=Path(os.environ['STATE_DIRECTORY'])/'starts'\ncounter.write_text(str(int(counter.read_text())+1) if counter.exists() else '1')\nfrom http.server import BaseHTTPRequestHandler,HTTPServer\nprint('service-log-ready '+os.environ.get('APP_SECRET','')+' '+os.environ.get('APP_LITERAL',''),flush=True)\nclass Handler(BaseHTTPRequestHandler):\n def do_GET(self):\n  good=hashlib.sha256(os.environ.get('APP_SECRET','').encode()).hexdigest()=='%x' and hashlib.sha256(os.environ.get('APP_LITERAL','').encode()).hexdigest()=='%x'\n  self.send_response(200 if good and self.path=='/' else 503)\n  self.end_headers()\n  self.wfile.write(b'ready')\nHTTPServer(('127.0.0.1',18751),Handler).serve_forever()\n", secretDigest, plainDigest)
		runtime.Process.Arguments = []string{directory + "/current/app.py"}
	}
	if bundle || language != nil {
		tech := "python"
		if language != nil {
			tech = language.runtime
		}
		ci := componentInput()
		ci["runtime"] = tech
		ci["version"] = 1
		expect(t, call(t, srv.URL, "PUT", base+"/components/"+component, ci, owner, origin), 200)
		componentVersion = 2
		entryName = "bin/runtime"
		entryContent = "#!/bin/sh\nprintf 'test runtime\\n'\n"
		templatePath := base + "/units/" + u + "/runtime-templates"
		group, groupErr := user.LookupGroupId("65534")
		if groupErr != nil {
			t.Fatal(groupErr)
		}
		input := projectrelease.RuntimeTemplateInput{ID: "linux-systemd-python-environment", Revision: 1, UnitVersion: 2, Directory: directory, Entry: entryName, User: "nobody", Group: group.Name}
		if language != nil {
			app := language
			entryName, entryContent = app.entry, string(app.files[app.entry])
			input.ID, input.Entry, input.Interpreter, input.Port = "linux-systemd-"+app.runtime, app.entry, app.interpreter, app.port
			if app.runtime == "dotnet" {
				vars := map[string]any{"version": 1, "items": []any{map[string]any{"name": "ASPNETCORE_URLS", "value": fmt.Sprintf("http://127.0.0.1:%d", app.port)}}}
				expect(t, call(t, srv.URL, "PUT", base+"/environments/"+environment+"/variables", vars, owner, origin), 204)
				environmentVersion = 2
			}
		}
		r := call(t, srv.URL, "POST", templatePath+"/preview", input, owner, origin)
		expect(t, r, 200)
		var preview projectrelease.RuntimeTemplatePreview
		decodeTest(t, r.body, &preview)
		r = call(t, srv.URL, "POST", templatePath+"/versions", projectrelease.TemplateVersionInput{Input: input, ReviewedSHA256: preview.SHA256}, owner, origin)
		expect(t, r, 200)
		var version projectrelease.TemplateVersion
		decodeTest(t, r.body, &version)
		runtime = preview.Config
		runtime.ReviewedTemplate = &version.TemplateVersionRef
	}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 2, Config: runtime}, owner, origin), 204)
	var content bytes.Buffer
	archive := zip.NewWriter(&content)
	header := &zip.FileHeader{Name: entryName, Method: zip.Deflate}
	if bundle {
		header.SetMode(0755)
	}
	entry, zipErr := archive.CreateHeader(header)
	if zipErr != nil {
		t.Fatal(zipErr)
	}
	if _, zipErr = entry.Write([]byte(entryContent)); zipErr != nil {
		t.Fatal(zipErr)
	}
	if language != nil {
		for _, name := range language.sortedCompanions() {
			w, e := archive.Create(name)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = w.Write(language.files[name]); e != nil {
				t.Fatal(e)
			}
		}
	}
	if zipErr = archive.Close(); zipErr != nil {
		t.Fatal(zipErr)
	}
	data := content.Bytes()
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
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "file-plan", UnitID: u, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string), UnitVersion: 5, ComponentVersion: componentVersion, EnvironmentVersion: environmentVersion}, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	if useEnvironment {
		expect(t, call(t, srv.URL, "PUT", base+"/secrets/"+secret, map[string]any{"version": 1, "value": "NEW_SECRET_MUST_NOT_REPLACE_PINNED_VERSION"}, owner, origin), 200)
	}
	var actor string
	if err := a.db.Row(ctx, "SELECT owner_id FROM release_projects WHERE id=$1", p).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	c := enrolledProbeAgent(t, srv, owner)
	c.ProbeAssetID = asset
	scope := projectservicejob.Scope{Owner: projectfilejob.Owner{ProjectID: p, UnitID: u, TargetID: asset, RunnerID: c.AgentID}, PublicationParent: directory, Name: "sample", User: "nobody", Group: "nogroup", UID: 65534, GID: 65534}
	if bundle || language != nil {
		scope.EnvironmentOnly = bundle
		scope.Name = runtime.Deployment.Systemd.Name
		scope.Group = runtime.Deployment.Systemd.Group
	}
	c.ServiceUnits = []agent.ServiceUnit{{Root: private, Scope: scope}}
	if err := a.bindAgentProbe(ctx, actor, c.AgentID, asset, 1, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := agent.InitServiceUnits(ctx, c); err != nil {
		t.Fatal(err)
	}
	startProbeAgent(t, c)
	return serviceFixtureData{Project: p, Unit: u, Asset: asset, Actor: actor, Plan: plan["id"].(string), Directory: directory, Agent: c, Input: projectrelease.ServiceRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: asset}}
}

func TestProjectEnvironmentPackageThroughAgent(t *testing.T) {
	if os.Getenv("NT_PDR_ENV_PACKAGE_TEST") != "1" {
		t.Skip("requires disposable Linux test container")
	}
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := configuredServiceFixture(t, a, srv, owner, "runtime-package", false, true, nil)
	assertRolloutListEligibility(t, srv, owner, f.Project, f.Plan, false)
	base := "/api/projects/" + f.Project
	run := postID(t, srv, base+"/plans/"+f.Plan+"/service-runs", f.Input, owner)
	path := base + "/service-runs/" + run
	r := call(t, srv.URL, "POST", path+"/preflight", map[string]any{}, owner, origin)
	expect(t, r, 200)
	if object(t, r)["ready"] != true {
		t.Fatal(string(r.body))
	}
	expect(t, call(t, srv.URL, "POST", path+"/start", map[string]any{}, owner, origin), 204)
	r = call(t, srv.URL, "GET", path, nil, owner, origin)
	expect(t, r, 200)
	view := object(t, r)
	if view["state"] != "succeeded" || view["canReadRuntime"] != false || view["canManageService"] != false {
		t.Fatal(view)
	}
	data, e := os.ReadFile(view["preparedExecutable"].(string))
	if e != nil || !strings.Contains(string(data), "test runtime") {
		t.Fatal(e)
	}
}

func TestProjectServiceRunsReservationAndReceipts(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02ServerWithPool(t, false, releaseClockSkewPool(t))
	owner := loginAs(t, srv, "accept-admin")
	f := serviceRunFixture(t, a, srv, owner, "service-runs")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	endpoint := base + "/plans/" + f.Plan + "/service-runs"
	response := call(t, srv.URL, "POST", endpoint, f.Input, owner, origin)
	expect(t, response, 200)
	id := object(t, response)["id"].(string)
	duplicate := call(t, srv.URL, "POST", endpoint, f.Input, owner, origin)
	expect(t, duplicate, 200)
	if object(t, duplicate)["id"] != id {
		t.Fatal("duplicate")
	}
	next := f.Input
	next.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", endpoint, next, owner, origin), 409)
	var reservations int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM release_asset_reservations WHERE asset_id=$1 AND run_id=$2", f.Asset, id).Scan(&reservations); err != nil || reservations != 1 {
		t.Fatal(reservations, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO release_file_instances(project_id,unit_id,asset_id,runner_id) VALUES($1,$2,$3,$4)`, f.Project, f.Unit, f.Asset, f.Agent.AgentID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO release_file_runs(project_id,unit_id,asset_id,plan_id,actor_id,idempotency_key,snapshot_sha256) VALUES($1,$2,$3,$4,$5,$6,$7)`, f.Project, f.Unit, f.Asset, f.Plan, f.Actor, uuid.NewString(), f.Input.SnapshotSHA256); err == nil {
		t.Fatal("file publish acquired service-owned asset")
	}
	target, err := a.connectivity.ResolveAgentService(ctx, f.Asset, f.Project, f.Unit)
	if err != nil {
		t.Fatal(err)
	}
	store := a.projectServiceStore("", "fixture")
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	dispatch, err := store.Begin(ctx, f.Actor, f.Project, id, serviceTarget(target), auth)
	if err != nil {
		t.Fatal(err)
	}
	clear(dispatch.Artifact)
	digest, _ := dispatch.Request.Digest(target.Scope)
	scopeDigest, _ := target.Scope.Digest()
	now := time.Now().UTC()
	start := dispatch.Request.Files.IssuedAt
	if start.After(now) || start.Nanosecond()%1000 != 0 {
		t.Fatal("database clock leaked into service lease")
	}
	if _, e := pool.Exec(ctx, "UPDATE release_test_clock_offset SET seconds=-2"); e != nil {
		t.Fatal(e)
	}
	receipt := projectservicejob.Receipt{Binding: dispatch.Request.Files.Binding, RequestSHA256: digest, ScopeSHA256: scopeDigest, State: projectrunner.Succeeded, Revision: 1, ArtifactSHA256: dispatch.Request.Files.ArtifactSHA256, ManifestSHA256: strings.Repeat("a", 64), CurrentArtifactSHA256: dispatch.Request.Files.ArtifactSHA256, DefinitionSHA256: strings.Repeat("b", 64), StartedAt: start, FinishedAt: now, Steps: []projectservicejob.Step{{Name: "check_candidate", State: "succeeded", StartedAt: start, FinishedAt: &now}}}
	receipt.Steps = fixtureServiceSteps(receipt, false)
	receipt.Retention = "complete"
	raw, _ := json.Marshal(receipt)
	// Browser cannot submit a fabricated receipt. Internal commit remains atomic
	// with audit, instance revision and reservation release.
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+id+"/complete", receipt, owner, origin), 501)
	if _, err = pool.Exec(ctx, `CREATE FUNCTION reject_service_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.services.succeeded' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_service_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_service_audit();`); err != nil {
		t.Fatal(err)
	}
	if err = store.Complete(ctx, f.Actor, f.Project, id, dispatch.ClaimToken, raw, auth); err == nil {
		t.Fatal("audit failure accepted")
	}
	var state string
	if err = pool.QueryRow(ctx, "SELECT state FROM release_service_runs WHERE id=$1", id).Scan(&state); err != nil || state != "running" {
		t.Fatal(state, err)
	}
	if _, err = pool.Exec(ctx, "DROP TRIGGER reject_service_audit ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	if err = store.Complete(ctx, f.Actor, f.Project, id, dispatch.ClaimToken, raw, auth); err != nil {
		t.Fatal(err)
	}
	view := call(t, srv.URL, "GET", base+"/service-runs/"+id, nil, owner, origin)
	expect(t, view, 200)
	if object(t, view)["state"] != "succeeded" || object(t, view)["revision"] != float64(1) {
		t.Fatal(string(view.body))
	}
	for _, secret := range []string{"claimToken", "scopeSha256", "runnerId", f.Agent.DeviceKey, f.Directory} {
		if strings.Contains(string(view.body), secret) {
			t.Fatal("private data leaked")
		}
	}
	if _, e := pool.Exec(ctx, "UPDATE release_test_clock_offset SET seconds=2"); e != nil {
		t.Fatal(e)
	}
	assertServiceOperationTransactions(t, a, srv, owner, f, id)
	response = call(t, srv.URL, "POST", endpoint, next, owner, origin)
	expect(t, response, 200)
	second := object(t, response)["id"].(string)
	dispatch, err = store.Begin(ctx, f.Actor, f.Project, second, serviceTarget(target), auth)
	if err != nil {
		t.Fatal(err)
	}
	clear(dispatch.Artifact)
	// A rollback must name the actual previous artifact, never an arbitrary hash.
	receipt.Binding = dispatch.Request.Files.Binding
	receipt.RequestSHA256, _ = dispatch.Request.Digest(target.Scope)
	receipt.Revision = 2
	receipt.State = projectrunner.Failed
	receipt.Retention = ""
	receipt.Reason = "health_failed_rolled_back"
	receipt.StartedAt = dispatch.Request.Files.IssuedAt
	receipt.FinishedAt = time.Now().UTC()
	receipt.Steps = []projectservicejob.Step{{Name: "restore_startup_policy", State: "succeeded", StartedAt: receipt.StartedAt, FinishedAt: &receipt.FinishedAt}}
	receipt.CurrentArtifactSHA256 = strings.Repeat("c", 64)
	receipt.Steps = fixtureServiceSteps(receipt, true)
	raw, _ = json.Marshal(receipt)
	if err = store.Complete(ctx, f.Actor, f.Project, second, dispatch.ClaimToken, raw, auth); !errors.Is(err, fault.Conflict) {
		t.Fatal("wrong rollback accepted", err)
	}
	receipt.CurrentArtifactSHA256 = dispatch.Request.Files.ArtifactSHA256
	raw, _ = json.Marshal(receipt)
	if err = store.Complete(ctx, f.Actor, f.Project, second, dispatch.ClaimToken, raw, auth); err != nil {
		t.Fatal(err)
	}
	preview := call(t, srv.URL, "GET", base+"/service-runs/"+id+"/rollback-plan", nil, owner, origin)
	expect(t, preview, 200)
	if object(t, preview)["currentRevision"] != float64(2) || object(t, preview)["sourceRevision"] != float64(1) {
		t.Fatal(string(preview.body))
	}
	rollbackInput := projectrelease.ServiceRollbackInput{IdempotencyKey: uuid.NewString(), UnitVersion: 5}
	if _, err = pool.Exec(ctx, `CREATE FUNCTION reject_service_rollback_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.services.rollback_prepared' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_service_rollback_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_service_rollback_audit();`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+id+"/rollback-plan", rollbackInput, owner, origin), 503)
	var version int64
	if err = pool.QueryRow(ctx, "SELECT version FROM release_units WHERE id=$1", f.Unit).Scan(&version); err != nil || version != 5 {
		t.Fatal("rollback preparation leaked", version, err)
	}
	if _, err = pool.Exec(ctx, "DROP TRIGGER reject_service_rollback_audit ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	prepared := call(t, srv.URL, "POST", base+"/service-runs/"+id+"/rollback-plan", rollbackInput, owner, origin)
	expect(t, prepared, 200)
	preparedPlan := object(t, prepared)
	duplicatePlan := call(t, srv.URL, "POST", base+"/service-runs/"+id+"/rollback-plan", rollbackInput, owner, origin)
	expect(t, duplicatePlan, 200)
	if object(t, duplicatePlan)["id"] != preparedPlan["id"] {
		t.Fatal("rollback duplicate")
	}
	endpoint = base + "/plans/" + preparedPlan["id"].(string) + "/service-runs"
	next.SnapshotSHA256 = preparedPlan["snapshotSha256"].(string)
	next.IdempotencyKey = uuid.NewString()
	response = call(t, srv.URL, "POST", endpoint, next, owner, origin)
	expect(t, response, 200)
	third := object(t, response)["id"].(string)
	dispatch, err = store.Begin(ctx, f.Actor, f.Project, third, serviceTarget(target), auth)
	if err != nil || dispatch.Request.Files.ExpectedRevision != 2 {
		t.Fatal(err)
	}
	clear(dispatch.Artifact)
	if err = store.Lost(ctx, f.Project, third, dispatch.ClaimToken); err != nil {
		t.Fatal(err)
	}
	next.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", endpoint, next, owner, origin), 409)
}

func TestProjectServiceNativeTLSDeployment(t *testing.T) {
	if os.Getenv("NT_SERVICEJOB_NATIVE") != "1" {
		t.Skip("requires isolated systemd test container")
	}
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := serviceRunFixture(t, a, srv, owner, "service-native", true)
	base := "/api/projects/" + f.Project
	endpoint := base + "/plans/" + f.Plan + "/service-runs"
	response := call(t, srv.URL, "POST", endpoint, f.Input, owner, origin)
	expect(t, response, 200)
	id := object(t, response)["id"].(string)
	preflightPath := base + "/service-runs/" + id + "/preflight"
	expect(t, call(t, srv.URL, "POST", preflightPath, map[string]any{"ready": true}, owner, origin), 400)
	if e := os.Chmod(f.Directory, 0777); e != nil {
		t.Fatal(e)
	}
	blocked := call(t, srv.URL, "POST", preflightPath, map[string]any{}, owner, origin)
	expect(t, blocked, 200)
	if object(t, blocked)["ready"] != false {
		t.Fatal("writable publication directory passed preflight")
	}
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+id+"/start", map[string]any{}, owner, origin), 409)
	var queuedState string
	var untouchedEpoch int64
	if e := pool.QueryRow(context.Background(), "SELECT r.state,i.lease_epoch FROM release_service_runs r JOIN release_service_instances i ON i.unit_id=r.unit_id AND i.asset_id=r.asset_id WHERE r.id=$1", id).Scan(&queuedState, &untouchedEpoch); e != nil || queuedState != "queued" || untouchedEpoch != 0 {
		t.Fatal("blocked preflight consumed execution", e)
	}
	if e := os.Chmod(f.Directory, 0755); e != nil {
		t.Fatal(e)
	}
	stateDirectory := (projectsystemd.Identity{ProjectID: f.Project, UnitID: f.Unit, Name: "sample"}).StateDirectory()
	if e := os.Mkdir(stateDirectory, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Chown(stateDirectory, 65534, 65534); e != nil {
		t.Fatal(e)
	}
	external := call(t, srv.URL, "POST", preflightPath, map[string]any{}, owner, origin)
	expect(t, external, 200)
	if object(t, external)["ready"] != false {
		t.Fatal("unmanaged existing data directory adopted")
	}
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+id+"/start", map[string]any{}, owner, origin), 409)
	if e := os.Remove(stateDirectory); e != nil {
		t.Fatal(e)
	}
	ready := call(t, srv.URL, "POST", preflightPath, map[string]any{}, owner, origin)
	expect(t, ready, 200)
	if object(t, ready)["ready"] != true {
		t.Fatal("prerequisites:", string(ready.body))
	}
	if entries, e := os.ReadDir(f.Agent.ServiceUnits[0].Root + "/candidates"); e != nil || len(entries) != 0 {
		t.Fatal("preflight created candidate files", e)
	}
	if _, err := pool.Exec(context.Background(), `CREATE FUNCTION reject_service_terminal() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.services.succeeded' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_service_terminal BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_service_terminal();`); err != nil {
		t.Fatal(err)
	}
	result := call(t, srv.URL, "POST", base+"/service-runs/"+id+"/start", map[string]any{}, owner, origin)
	diagnosticRoot, diagnosticErr := os.OpenRoot(f.Agent.ServiceUnits[0].Root)
	if diagnosticErr == nil {
		local, localErr := projectservicejob.Inspect(context.Background(), diagnosticRoot, f.Agent.ServiceUnits[0].Scope)
		t.Logf("local journal: revision=%d records=%d error=%v", local.Revision, len(local.Records), localErr)
		for _, record := range local.Records {
			t.Logf("local state=%s reason=%s steps=%+v", record.State, record.Reason, record.Steps)
		}
		diagnosticRoot.Close()
	}
	expect(t, result, 503)
	unknown := call(t, srv.URL, "GET", base+"/service-runs/"+id, nil, owner, origin)
	expect(t, unknown, 200)
	if object(t, unknown)["state"] != "unknown" {
		t.Fatal(string(unknown.body))
	}
	if _, err := pool.Exec(context.Background(), "DROP TRIGGER reject_service_terminal ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+id+"/reconcile", map[string]any{"state": "succeeded"}, owner, origin), 400)
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+id+"/reconcile", map[string]any{}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+id+"/reconcile", map[string]any{}, owner, origin), 204)
	view := call(t, srv.URL, "GET", base+"/service-runs/"+id, nil, owner, origin)
	expect(t, view, 200)
	if object(t, view)["state"] != "succeeded" || object(t, view)["revision"] != float64(1) {
		t.Fatal(string(view.body))
	}
	assertServiceLogs := func(runID string) {
		t.Helper()
		response := call(t, srv.URL, "GET", base+"/service-runs/"+runID+"/logs", nil, owner, origin)
		expect(t, response, 200)
		value := object(t, response)
		text, _ := value["text"].(string)
		if !strings.Contains(text, "service-log-ready") || !strings.Contains(text, "[REDACTED]") || strings.Contains(text, "FIXED_SERVICE_SECRET") || strings.Contains(text, "literal $HOME") || value["scope"] != "current-service-invocation" || value["activeState"] != "active" {
			t.Fatal("service log redaction or scope failed")
		}
	}
	assertServiceLogs(id)
	// A failed audit must withhold even already-read log text.
	if _, e := pool.Exec(context.Background(), `CREATE FUNCTION reject_service_logs() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.services.logs_viewed' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_service_logs BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_service_logs();`); e != nil {
		t.Fatal(e)
	}
	blockedLogs := call(t, srv.URL, "GET", base+"/service-runs/"+id+"/logs", nil, owner, origin)
	expect(t, blockedLogs, 503)
	if strings.Contains(string(blockedLogs.body), "service-log-ready") {
		t.Fatal("audit failure exposed logs")
	}
	if _, e := pool.Exec(context.Background(), "DROP TRIGGER reject_service_logs ON operation_logs"); e != nil {
		t.Fatal(e)
	}
	firstDefinition := object(t, view)["definitionSha256"]
	var previous projectrelease.ReleasePlanDetail
	err := a.db.Within(context.Background(), func(ctx context.Context) error {
		var e error
		previous, e = projectrelease.New(a.db).ReleasePlan(ctx, f.Actor, f.Project, f.Plan)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	runtime := previous.Snapshot.Runtime
	runtime.Health.Path = "/missing-health-endpoint"
	runtime.Health.Attempts = 1
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+f.Unit+"/runtime", projectrelease.RuntimeInput{Version: 5, Config: runtime}, owner, origin), 204)
	nextPlan := call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "health-failure", UnitID: f.Unit, ReleaseVersionID: previous.ReleaseVersionID, ManifestSHA256: previous.Snapshot.ManifestSHA256, UnitVersion: 6, ComponentVersion: 1, EnvironmentVersion: previous.Snapshot.Environment.Version}, owner, origin)
	expect(t, nextPlan, 200)
	plan := object(t, nextPlan)
	next := f.Input
	next.IdempotencyKey = uuid.NewString()
	next.SnapshotSHA256 = plan["snapshotSha256"].(string)
	created := call(t, srv.URL, "POST", base+"/plans/"+plan["id"].(string)+"/service-runs", next, owner, origin)
	expect(t, created, 200)
	nextID := object(t, created)["id"].(string)
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+nextID+"/start", map[string]any{}, owner, origin), 204)
	failed := call(t, srv.URL, "GET", base+"/service-runs/"+nextID, nil, owner, origin)
	expect(t, failed, 200)
	failedView := object(t, failed)
	if failedView["state"] != "failed" || failedView["reason"] != "health_failed_rolled_back" || failedView["revision"] != float64(2) || failedView["definitionSha256"] != firstDefinition {
		t.Fatal(string(failed.body))
	}
	expect(t, call(t, srv.URL, "GET", base+"/service-runs/"+id+"/logs", nil, owner, origin), 409)
	assertServiceLogs(nextID)
	assertNativeRepairRestart(t, srv, pool, owner, base, plan["id"].(string), f.Unit, nextID, next.SnapshotSHA256, stateDirectory+"/starts")
	previousCount, countErr := os.ReadFile(stateDirectory + "/starts")
	starts, parseErr := strconv.Atoi(string(previousCount))
	if countErr != nil || parseErr != nil || starts < 2 {
		t.Fatal("application data lost during health rollback", countErr, parseErr)
	}
	runtime.Health.Path = "/"
	runtime.Health.Attempts = 10
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+f.Unit+"/runtime", projectrelease.RuntimeInput{Version: 6, Config: runtime}, owner, origin), 204)
	rollback := call(t, srv.URL, "POST", base+"/service-runs/"+id+"/rollback-plan", projectrelease.ServiceRollbackInput{IdempotencyKey: uuid.NewString(), UnitVersion: 7}, owner, origin)
	expect(t, rollback, 200)
	rollbackPlan := object(t, rollback)
	next.IdempotencyKey = uuid.NewString()
	next.SnapshotSHA256 = rollbackPlan["snapshotSha256"].(string)
	third := call(t, srv.URL, "POST", base+"/plans/"+rollbackPlan["id"].(string)+"/service-runs", next, owner, origin)
	expect(t, third, 200)
	thirdID := object(t, third)["id"].(string)
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+thirdID+"/start", map[string]any{}, owner, origin), 204)
	thirdView := call(t, srv.URL, "GET", base+"/service-runs/"+thirdID, nil, owner, origin)
	expect(t, thirdView, 200)
	if object(t, thirdView)["state"] != "succeeded" || object(t, thirdView)["revision"] != float64(3) {
		t.Fatal(string(thirdView.body))
	}
	root, err := os.OpenRoot(f.Agent.ServiceUnits[0].Root)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	journal, err := projectservicejob.Inspect(context.Background(), root, f.Agent.ServiceUnits[0].Scope)
	if err != nil || len(journal.Records) != 3 || journal.Records[0].State != projectrunner.Succeeded || journal.Records[1].State != projectrunner.Failed || journal.Records[1].Current == nil || journal.Records[1].Current.Definition != journal.Records[0].Current.Definition || journal.Records[2].State != projectrunner.Succeeded {
		t.Fatal(err)
	}
	assertServiceLogs(thirdID)
	actual := call(t, srv.URL, "GET", base+"/service-runs/"+thirdID+"/runtime", nil, owner, origin)
	expect(t, actual, 200)
	if v := object(t, actual); v["activeState"] != "active" || v["health"] != "healthy" || v["startupMatches"] != true || v["scope"] != "current-service-runtime-v1" {
		t.Fatal("unexpected runtime", string(actual.body))
	}
	expect(t, call(t, srv.URL, "GET", base+"/service-runs/"+id+"/runtime", nil, owner, origin), 409)
	if object(t, thirdView)["retention"] != "complete" || len(journal.PrunedIDs) != 1 || len(journal.PendingPrune) != 0 {
		t.Fatal("version retention did not finish")
	}
	count, e := os.ReadFile(stateDirectory + "/starts")
	if e != nil || string(count) != strconv.Itoa(starts+1) {
		t.Fatal("application data lost across upgrade, rollback or retention", string(count), e)
	}
	st, e := os.Stat(stateDirectory)
	if e != nil || st.Mode().Perm() != 0700 {
		t.Fatal("data directory permissions", e)
	}
	retired := journal.Records[1].Desired
	for _, name := range []string{retired.Spec.EnvironmentFile, f.Agent.ServiceUnits[0].Root + "/candidates/stage-" + retired.Publication.Source.AttemptID, f.Directory + "/unit-" + f.Unit + "/" + retired.Publication.Directory()} {
		if _, e := os.Stat(name); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("retired version remains", e)
		}
	}
	for _, record := range []projectservicejob.Record{journal.Records[0], journal.Records[2]} {
		if _, e := os.Stat(record.Desired.Spec.EnvironmentFile); e != nil {
			t.Fatal("protected environment removed", e)
		}
		if _, e := os.Stat(f.Directory + "/unit-" + f.Unit + "/" + record.Desired.Publication.Directory()); e != nil {
			t.Fatal("protected publication removed", e)
		}
	}
	expect(t, call(t, srv.URL, "GET", base+"/service-runs/"+nextID+"/logs", nil, owner, origin), 409)
	assertServiceEnvironmentRedacted(t, a, f.Project)
	serialized, _ := json.Marshal(journal)
	if strings.Contains(string(serialized), "FIXED_SERVICE_SECRET") || strings.Contains(string(serialized), "literal $HOME") {
		t.Fatal("environment plaintext in agent journal")
	}
	// Actual state is separate from the historical successful deployment.
	current := journal.Records[2].Installed

	operationPath := base + "/service-runs/" + thirdID + "/operations"
	makeOperation := func(action string) string {
		t.Helper()
		response := call(t, srv.URL, "POST", operationPath, projectrelease.ServiceOperationInput{Action: action, IdempotencyKey: uuid.NewString()}, owner, origin)
		expect(t, response, 200)
		return object(t, response)["id"].(string)
	}
	activeStart := makeOperation("start")
	expect(t, call(t, srv.URL, "POST", base+"/service-operations/"+activeStart+"/start", map[string]any{}, owner, origin), 204)
	if _, e := pool.Exec(context.Background(), `CREATE FUNCTION reject_native_operation() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.service-operations.succeeded' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_native_operation BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_native_operation();`); e != nil {
		t.Fatal(e)
	}
	stopped := makeOperation("stop")
	expect(t, call(t, srv.URL, "POST", base+"/service-operations/"+stopped+"/start", map[string]any{}, owner, origin), 503)
	var uncertain string
	if e := pool.QueryRow(context.Background(), "SELECT state FROM release_service_operations WHERE id=$1", stopped).Scan(&uncertain); e != nil || uncertain != "unknown" {
		t.Fatal("missing unknown operation", uncertain, e)
	}
	expect(t, call(t, srv.URL, "GET", base+"/service-runs/"+thirdID+"/runtime", nil, owner, origin), 409)
	if _, e := pool.Exec(context.Background(), "DROP TRIGGER reject_native_operation ON operation_logs"); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", base+"/service-operations/"+stopped+"/reconcile", map[string]any{}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", base+"/service-operations/"+stopped+"/reconcile", map[string]any{}, owner, origin), 204)

	actual = call(t, srv.URL, "GET", base+"/service-runs/"+thirdID+"/runtime", nil, owner, origin)
	expect(t, actual, 200)
	if v := object(t, actual); v["activeState"] != "inactive" || v["health"] != "not_running" || v["mainPid"] != float64(0) {
		t.Fatal("stopped state not observed", string(actual.body))
	}
	if _, e := projectsystemd.SetEnabled(context.Background(), current.Definition, true); e != nil {
		t.Fatal(e)
	}
	actual = call(t, srv.URL, "GET", base+"/service-runs/"+thirdID+"/runtime", nil, owner, origin)
	expect(t, actual, 200)
	if object(t, actual)["startupMatches"] != false || object(t, actual)["startupEnabled"] != true {
		t.Fatal("startup drift not reported")
	}
	if _, e := projectsystemd.SetEnabled(context.Background(), current.Definition, false); e != nil {
		t.Fatal(e)
	}

	restarted := makeOperation("restart")
	expect(t, call(t, srv.URL, "POST", base+"/service-operations/"+restarted+"/start", map[string]any{}, owner, origin), 204)
	operationHistory := call(t, srv.URL, "GET", operationPath, nil, owner, origin)
	expect(t, operationHistory, 200)
	if object(t, operationHistory)["total"] != float64(3) {
		t.Fatal("native operation history")
	}

	if _, e := pool.Exec(context.Background(), `CREATE FUNCTION reject_service_runtime() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.services.runtime_viewed' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_service_runtime BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_service_runtime();`); e != nil {
		t.Fatal(e)
	}
	actual = call(t, srv.URL, "GET", base+"/service-runs/"+thirdID+"/runtime", nil, owner, origin)
	expect(t, actual, 503)
	if strings.Contains(string(actual.body), "activeState") {
		t.Fatal("audit failure exposed runtime")
	}
	if _, e := pool.Exec(context.Background(), "DROP TRIGGER reject_service_runtime ON operation_logs"); e != nil {
		t.Fatal(e)
	}
	assertNativeInterruptedOperation(t, a, srv, owner, f, thirdID)
	if _, e := pool.Exec(context.Background(), "UPDATE release_service_instances SET quarantined=true WHERE project_id=$1", f.Project); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", base+"/service-runs/"+thirdID+"/logs", nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "GET", base+"/service-runs/"+thirdID+"/runtime", nil, owner, origin), 409)
}

func fixtureServiceSteps(r projectservicejob.Receipt, previous bool) []projectservicejob.Step {
	names := []string{"publish_candidate"}
	if previous {
		names = append(names, "stop_previous")
	}
	names = append(names, "install_candidate", "start_candidate", "check_candidate")
	if r.State == projectrunner.Succeeded {
		names = append(names, "set_startup_policy")
	} else {
		names = append(names, "stop_failed_candidate", "restore_previous_definition", "start_previous", "check_previous", "restore_startup_policy")
	}
	steps := []projectservicejob.Step{}
	for _, name := range names {
		state := "succeeded"
		if name == "check_candidate" && r.State == projectrunner.Failed {
			state = "failed"
		}
		finished := r.StartedAt
		steps = append(steps, projectservicejob.Step{Name: name, State: state, StartedAt: r.StartedAt, FinishedAt: &finished})
	}
	return steps
}

func assertServiceEnvironmentRedacted(t *testing.T, a *App, project string) {
	t.Helper()
	var evidence string
	if err := a.db.Row(context.Background(), `SELECT coalesce(string_agg(request::text||coalesce(receipt::text,''),''),'') FROM release_service_runs WHERE project_id=$1`, project).Scan(&evidence); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(evidence, serviceFixtureSecret) || strings.Contains(evidence, "NEW_SECRET_MUST_NOT_REPLACE_PINNED_VERSION") {
		t.Fatal("secret persisted in run")
	}
	if err := a.db.Row(context.Background(), `SELECT coalesce(string_agg(details::text,''),'') FROM operation_logs WHERE action LIKE 'project.%'`).Scan(&evidence); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(evidence, serviceFixtureSecret) {
		t.Fatal("secret leaked into audit")
	}
}

func TestProjectServiceRunsEnvironmentBinding(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := serviceRunFixture(t, a, srv, owner, "service-environment", true)
	response := call(t, srv.URL, "POST", "/api/projects/"+f.Project+"/plans/"+f.Plan+"/service-runs", f.Input, owner, origin)
	expect(t, response, 200)
	id := object(t, response)["id"].(string)
	ctx := context.Background()
	target, err := a.connectivity.ResolveAgentService(ctx, f.Asset, f.Project, f.Unit)
	if err != nil {
		t.Fatal(err)
	}
	store := a.projectServiceStore("", "fixture")
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	if _, err = store.Begin(ctx, f.Actor, f.Project, id, serviceTarget(target), auth); !errors.Is(err, fault.Denied) {
		t.Fatal("missing secret key accepted", err)
	}
	dispatch, err := store.Begin(ctx, f.Actor, f.Project, id, serviceTarget(target), auth, a.config.VaultKey)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(dispatch.Environment)
	clear(dispatch.Artifact)
	variables, err := projectenvironment.Decode(dispatch.Environment)
	if err != nil || len(variables) != 2 || variables[0].Value != serviceFixturePlain || variables[1].Value != serviceFixtureSecret {
		t.Fatal("pinned environment mismatch")
	}
	if dispatch.Request.VerifyEnvironment(dispatch.Environment) != nil || dispatch.Request.VerifyEnvironment([]byte("bad")) == nil {
		t.Fatal("environment binding")
	}
	assertServiceEnvironmentRedacted(t, a, f.Project)
}

func TestProjectServiceRunsExpiryCancellationAndRestore(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := serviceRunFixture(t, a, srv, owner, "service-expiry")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	endpoint := base + "/plans/" + f.Plan + "/service-runs"
	create := func() string {
		t.Helper()
		f.Input.IdempotencyKey = uuid.NewString()
		r := call(t, srv.URL, "POST", endpoint, f.Input, owner, origin)
		expect(t, r, 200)
		return object(t, r)["id"].(string)
	}
	store := a.projectServiceStore("", "fixture")
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	id := create()
	expect(t, call(t, srv.URL, "POST", base+"/service-runs/"+id+"/cancel", map[string]any{}, owner, origin), 204)
	id = create()
	if _, err := pool.Exec(ctx, "UPDATE release_service_runs SET queue_until=now()-interval '1 second' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if err := store.ExpireBatch(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := store.Get(ctx, f.Actor, f.Project, id, auth)
	if err != nil || r.State != projectrunner.Cancelled || r.Reason != "queue_expired" {
		t.Fatal(r.State, err)
	}
	id = create()
	target, err := a.connectivity.ResolveAgentService(ctx, f.Asset, f.Project, f.Unit)
	if err != nil {
		t.Fatal(err)
	}
	dispatch, err := store.Begin(ctx, f.Actor, f.Project, id, serviceTarget(target), auth)
	if err != nil {
		t.Fatal(err)
	}
	clear(dispatch.Artifact)
	q := dispatch.Request
	q.Files.IssuedAt = time.Now().UTC().Truncate(time.Microsecond).Add(-2 * time.Minute)
	q.Files.Deadline = q.Files.IssuedAt.Add(time.Minute)
	raw, _ := json.Marshal(q)
	digest, _ := q.Digest(target.Scope)
	if _, err = pool.Exec(ctx, "UPDATE release_service_runs SET request=$2,request_sha256=$3,started_at=$4,deadline=$5 WHERE id=$1", id, raw, digest, q.Files.IssuedAt, q.Files.Deadline); err != nil {
		t.Fatal(err)
	}
	if err = store.ExpireBatch(ctx); err != nil {
		t.Fatal(err)
	}
	r, err = store.Get(ctx, f.Actor, f.Project, id, auth)
	if err != nil || r.State != projectrunner.Unknown {
		t.Fatal(r.State, err)
	}
	if err = a.db.Within(ctx, store.QuarantineRestore); err != nil {
		t.Fatal(err)
	}
	var quarantined bool
	if err = pool.QueryRow(ctx, "SELECT quarantined FROM release_service_instances WHERE unit_id=$1", f.Unit).Scan(&quarantined); err != nil || !quarantined {
		t.Fatal(quarantined, err)
	}
	f.Input.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", endpoint, f.Input, owner, origin), 409)
}
