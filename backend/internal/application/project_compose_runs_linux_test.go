//go:build linux

package application

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"testing"
	"time"

	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectfilejob"
)

// Endpoint fixture runs the actual Docker CLI adapter against controlled CLI
// responses. Native daemon/container behavior has a separate lifecycle test.
func composeRunFixture(t *testing.T, project, unit string) (projectcompose.Config, *projectcompose.Client, []byte, projectrelease.HealthConfig) {
	t.Helper()
	cfg := projectcompose.Config{Services: []projectcompose.Service{{Name: "web", Image: "docker.io/library/node@sha256:" + strings.Repeat("a", 64), UID: 1000, GID: 1000, MemoryMiB: 64, CPUPercent: 100, PIDs: 32, Restart: "no"}}}
	d, e := projectcompose.Render(projectcompose.Identity{ProjectID: project, UnitID: unit}, "amd64", cfg)
	if e != nil {
		t.Fatal(e)
	}
	data := composeFixtureZIP(t, cfg)
	dir := t.TempDir()
	client := &projectcompose.Client{Binary: filepath.Join(dir, "docker"), ConfigDirectory: dir, WorkDirectory: dir, Endpoint: "unix:///test/compose.sock"}
	labels := map[string]string{"io.next-terminal.project": project, "io.next-terminal.unit": unit, "io.next-terminal.definition": d.LabelSHA256, "com.docker.compose.project": d.ProjectName, "com.docker.compose.service": "web", "com.docker.compose.oneoff": "False"}
	row := map[string]any{"Id": strings.Repeat("c", 64), "Config": map[string]any{"Image": cfg.Services[0].Image, "User": "1000:1000", "Labels": labels}, "HostConfig": map[string]any{"ReadonlyRootfs": true, "NetworkMode": d.ProjectName + "_default", "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges:true"}, "Memory": 64 << 20, "NanoCPUs": 1000000000, "PidsLimit": 32}, "State": map[string]any{"StartedAt": "2026-01-01T00:00:00Z", "Status": "running", "Running": true, "Health": map[string]string{"Status": "healthy"}}}
	raw, _ := json.Marshal([]any{row})
	if e = os.WriteFile(filepath.Join(dir, "containers"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	testCLI := `#!/bin/sh
set -eu
shift 4
case "$1 $2" in
 "ps --all") if test -f deployed; then echo fixture; fi ;;
 "network ls") ;;
 "info --format") echo linux ;;
 "image inspect") echo '[{"Os":"linux","Architecture":"amd64","Config":{"Healthcheck":{"Test":["CMD","probe"]}}}]' ;;
 "container inspect") if test -f stopped; then /bin/sed -e 's/"running"/"exited"/' -e 's/"Running":true/"Running":false/' containers; elif test -f unhealthy; then /bin/sed 's/"healthy"/"unhealthy"/g' containers; else /bin/cat containers; fi ;;
 "compose --project-name") case "$*" in
    *" up --detach"*) echo deployed >> deployed
        if test -f fail-next; then /bin/mv fail-next unhealthy; else /bin/rm -f unhealthy; fi ;;
    *" stop --timeout"*) echo stopped > stopped; echo stop >> actions ;;
    *" start") /bin/rm -f stopped; echo start >> actions ;;
    *" restart --timeout"*) /bin/rm -f stopped; /bin/sed -i 's/2026-01-01T00:00:00Z/2026-01-02T00:00:00Z/' containers; echo restart >> actions ;;
    *" down --timeout"*) /bin/rm -f deployed unhealthy ;;
  esac ;;
 *) exit 3 ;;
esac
`
	if e = os.WriteFile(client.Binary, []byte(testCLI), 0700); e != nil {
		t.Fatal(e)
	}
	return cfg, client, data, projectrelease.HealthConfig{Kind: "none"}
}

func composeFixtureZIP(t *testing.T, cfg projectcompose.Config) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	entry, e := z.Create(projectcompose.ManifestName)
	if e != nil {
		t.Fatal(e)
	}
	if e = json.NewEncoder(entry).Encode(cfg); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}

func TestProjectComposeAPIAgentDispatch(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileOrComposeRunFixture(t, a, srv, owner, "compose-dispatch", composeRunFixture)
	base := "/api/projects/" + f.Project
	route := base + "/plans/" + f.Plan + "/file-runs"
	history := call(t, srv.URL, "GET", route, nil, owner, origin)
	expect(t, history, 200)
	if object(t, history)["canCreate"] != true {
		t.Fatal("missing compose history access")
	}
	r := call(t, srv.URL, "POST", route, f.Input, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 409)
	status := call(t, srv.URL, "GET", base+"/file-runs/"+id, nil, owner, origin)
	expect(t, status, 200)
	if object(t, status)["state"] != "succeeded" || object(t, status)["revision"] != float64(1) {
		t.Fatal(string(status.body))
	}
	data, e := os.ReadFile(filepath.Join(f.Agent.FileUnits[0].Compose.WorkDirectory, "deployed"))
	if e != nil || string(data) != "deployed\n" {
		t.Fatal("expected one Compose mutation", e)
	}
	// Advance the local revision, then edit the unit to differ from the
	// historical plan. Plan preparation must restore both the artifact and images.
	next := f.Input
	next.IdempotencyKey = uuid.NewString()
	second := call(t, srv.URL, "POST", route, next, owner, origin)
	expect(t, second, 200)
	secondID := object(t, second)["id"].(string)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+secondID+"/start", map[string]any{}, owner, origin), 204)
	runtimePath := base + "/units/" + f.Unit + "/runtime"
	current := call(t, srv.URL, "GET", runtimePath, nil, owner, origin)
	expect(t, current, 200)
	var unit projectrelease.UnitRuntime
	if e = json.Unmarshal(current.body, &unit); e != nil {
		t.Fatal(e)
	}
	original := unit.Config.Deployment.Compose.Services[0].Image
	unit.Config.Deployment.Compose.Services[0].Image = "docker.io/library/node@sha256:" + strings.Repeat("b", 64)
	expect(t, call(t, srv.URL, "PUT", runtimePath, projectrelease.RuntimeInput{Config: unit.Config, Version: unit.Unit.Version}, owner, origin), 204)
	path := base + "/file-runs/" + id + "/rollback-plan"
	in := projectrelease.FileRollbackInput{UnitVersion: unit.Unit.Version + 1, IdempotencyKey: uuid.NewString()}
	rollback := call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, rollback, 200)
	if object(t, rollback)["configurationChanged"] != false {
		t.Fatal("rollback already stale")
	}
	current = call(t, srv.URL, "GET", runtimePath, nil, owner, origin)
	expect(t, current, 200)
	if e = json.Unmarshal(current.body, &unit); e != nil || unit.Config.Deployment.Compose.Services[0].Image != original {
		t.Fatal("wrong rollback image", e)
	}
}

func TestProjectComposeVerifiedFailureReleasesReservation(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	fixture := fileOrComposeRunFixture(t, a, srv, owner, "compose-recovery", composeRunFixture)
	base := "/api/projects/" + fixture.Project
	for i, reason := range []string{"health_failed_removed", "", "health_failed_rolled_back", ""} {
		if reason != "" {
			if err := os.WriteFile(filepath.Join(fixture.Agent.FileUnits[0].Compose.WorkDirectory, "fail-next"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		fixture.Input.IdempotencyKey = uuid.NewString()
		r := call(t, srv.URL, "POST", base+"/plans/"+fixture.Plan+"/file-runs", fixture.Input, owner, origin)
		expect(t, r, 200)
		id := object(t, r)["id"].(string)
		expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 204)
		view := call(t, srv.URL, "GET", base+"/file-runs/"+id, nil, owner, origin)
		expect(t, view, 200)
		out := object(t, view)
		if out["revision"] != float64(i+1) || out["reason"] != reason {
			t.Fatal(out)
		}
		if reason == "" && out["state"] != "succeeded" || reason != "" && out["state"] != "failed" {
			t.Fatal(out)
		}
		if reason == "health_failed_rolled_back" && out["currentArtifactSha256"] == nil {
			t.Fatal("missing recovery evidence")
		}
		observed := call(t, srv.URL, "GET", base+"/file-runs/"+id+"/compose-runtime", nil, owner, origin)
		expect(t, observed, 200)
		want := map[string]string{"": "healthy", "health_failed_removed": "removed", "health_failed_rolled_back": "previous_healthy"}[reason]
		if got := object(t, observed); got["state"] != want || got["observedAt"] == nil {
			t.Fatal(got)
		}
	}
}

func testComposeControls(t *testing.T, srv *httptest.Server, owner *http.Cookie, base, run string) {
	t.Helper()
	path := run + "/operations"
	for i, action := range []string{"stop", "start", "restart"} {
		input := map[string]string{"action": action, "idempotencyKey": uuid.NewString()}
		r := call(t, srv.URL, "POST", path, input, owner, origin)
		expect(t, r, 200)
		id := object(t, r)["id"]
		r = call(t, srv.URL, "POST", path, input, owner, origin)
		expect(t, r, 200)
		if object(t, r)["id"] != id {
			t.Fatal("operation idempotency")
		}
		list := readTargets(t, srv, owner, path)["items"].([]any)
		op := list[0].(map[string]any)
		if len(list) != i+1 || op["state"] != "succeeded" || op["action"] != action {
			t.Fatal("operation history", list)
		}
		live := readTargets(t, srv, owner, run+"/compose-runtime")
		if action == "stop" && live["state"] != "stopped" || action != "stop" && live["state"] != "healthy" {
			t.Fatal("operation runtime", live)
		}
		expect(t, call(t, srv.URL, "POST", base+"/file-operations/"+id.(string)+"/reconcile", map[string]any{}, owner, origin), 409)
	}
}
func TestProjectComposeOperations(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02ServerWithPool(t, false, releaseClockSkewPool(t))
	owner := loginAs(t, srv, "accept-admin")
	f := fileOrComposeRunFixture(t, a, srv, owner, "compose-ops", composeRunFixture)
	base := "/api/projects/" + f.Project
	r := call(t, srv.URL, "POST", base+"/plans/"+f.Plan+"/file-runs", f.Input, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	run := base + "/file-runs/" + id
	expect(t, call(t, srv.URL, "POST", run+"/start", map[string]any{}, owner, origin), 204)
	testComposeControls(t, srv, owner, base, run)
	marker := filepath.Join(f.Agent.FileUnits[0].Compose.WorkDirectory, "unhealthy")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := readTargets(t, srv, owner, run+"/compose-runtime"); got["state"] != "unhealthy" {
		t.Fatal("verified unhealthy runtime", got)
	}
	control := func(action, want string) {
		t.Helper()
		response := call(t, srv.URL, "POST", run+"/operations", map[string]string{"action": action, "idempotencyKey": uuid.NewString()}, owner, origin)
		expect(t, response, 200)
		if actual := readTargets(t, srv, owner, run+"/compose-runtime")["state"]; actual != want {
			t.Fatal("control from unhealthy instance", action, actual)
		}
	}
	control("stop", "stopped")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	setReleaseDBClockOffset(t, pool, -2)
	control("start", "healthy")
	setReleaseDBClockOffset(t, pool, 2)
	// Simulate control-plane loss before dispatch. The held lease blocks all
	// competing deployments until a fresh connection proves non-admission.
	store := a.projectFileStore("", "fixture")
	op, created, e := store.BeginFileOperation(context.Background(), f.Actor, f.Project, id, projectrelease.ServiceOperationInput{Action: "restart", IdempotencyKey: uuid.NewString()}, projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1")), func(context.Context, projectrelease.FileRun) error { return nil })
	if e != nil || !created {
		t.Fatal(op, e)
	}
	f.Input.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", base+"/plans/"+f.Plan+"/file-runs", f.Input, owner, origin), 409)
	expired := base + "/file-operations/" + op.ID + "/reconcile"
	expect(t, call(t, srv.URL, "POST", expired, map[string]any{}, owner, origin), 409)
	list := func() map[string]any {
		t.Helper()
		for _, entry := range readTargets(t, srv, owner, run+"/operations")["items"].([]any) {
			row := entry.(map[string]any)
			if row["id"] == op.ID {
				return row
			}
		}
		t.Fatal("operation missing from history")
		return nil
	}
	if list()["canReconcile"] != false {
		t.Fatal("unexpired operation shown as recoverable")
	}
	adjust := func(delta time.Duration) {
		t.Helper()
		deadline := time.Now().UTC().Add(delta)
		if _, err := pool.Exec(t.Context(), `UPDATE release_file_operations SET started_at=$2::timestamptz-interval '1 minute',deadline=$2 WHERE id=$1`, op.ID, deadline); err != nil {
			t.Fatal(err)
		}
	}
	adjust(1500 * time.Millisecond)
	if e = store.ExpireFileOperations(t.Context()); e != nil {
		t.Fatal(e)
	}
	if got := list(); got["state"] != "running" {
		t.Fatal("database expired operation prematurely", got)
	}
	setReleaseDBClockOffset(t, pool, -2)
	adjust(-500 * time.Millisecond)
	if e = store.ExpireFileOperations(t.Context()); e != nil {
		t.Fatal(e)
	}
	if got := list(); got["state"] != "unknown" || got["canReconcile"] != true {
		t.Fatal("expired operation remains live", got)
	}
	expect(t, call(t, srv.URL, "POST", expired, map[string]any{}, owner, origin), 204)
	var state, reason string
	if e = pool.QueryRow(context.Background(), "SELECT state,reason FROM release_file_operations WHERE id=$1", op.ID).Scan(&state, &reason); e != nil || state != "failed" || reason != "operation_not_applied" {
		t.Fatal(state, reason, e)
	}
	writes, e := os.ReadFile(filepath.Join(f.Agent.FileUnits[0].Compose.WorkDirectory, "actions"))
	if e != nil || string(writes) != "stop\nstart\nrestart\nstop\nstart\n" {
		t.Fatal(string(writes), e)
	}
	r = call(t, srv.URL, "POST", base+"/plans/"+f.Plan+"/file-runs", f.Input, owner, origin)
	expect(t, r, 200)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+object(t, r)["id"].(string)+"/start", map[string]any{}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", run+"/operations", map[string]string{"action": "stop", "idempotencyKey": uuid.NewString()}, owner, origin), 409)
}

func TestProjectComposeOperationInterruptedRestart(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := fileOrComposeRunFixture(t, a, srv, owner, "interrupted-restart", composeRunFixture)
	base := "/api/projects/" + f.Project
	r := call(t, srv.URL, "POST", base+"/plans/"+f.Plan+"/file-runs", f.Input, owner, origin)
	expect(t, r, 200)
	run := base + "/file-runs/" + object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "POST", run+"/start", map[string]any{}, owner, origin), 204)
	r = call(t, srv.URL, "POST", run+"/operations", map[string]string{"action": "restart", "idempotencyKey": uuid.NewString()}, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	if got := readTargets(t, srv, owner, run+"/operations")["items"].([]any)[0].(map[string]any)["state"]; got != "succeeded" {
		t.Fatal(got)
	}
	// Reconstruct the durable state immediately after the Docker call and before
	// recording its result. Move both original lease timestamps back to test expiry.
	path := filepath.Join(f.Directory, "execution.json")
	archived, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var j struct {
		Version int `json:"version"`
		projectfilejob.View
	}
	if e = json.Unmarshal(archived, &j); e != nil || len(j.Operations) != 1 {
		t.Fatal("missing operation journal", e)
	}
	entry := &j.Operations[0]
	entry.Result = nil
	entry.Operation.IssuedAt = entry.Operation.IssuedAt.Add(-3 * time.Minute)
	entry.Operation.Deadline = entry.Operation.Deadline.Add(-3 * time.Minute)
	raw, e := json.Marshal(j)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Exec(ctx, `UPDATE release_file_operations SET state='unknown',reason='operation_unconfirmed',result=NULL,started_at=$2,deadline=$3 WHERE id=$1`, id, entry.Operation.IssuedAt, entry.Operation.Deadline); e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Exec(ctx, `UPDATE release_file_instances SET operation_revision=operation_revision-1 WHERE project_id=$1`, f.Project); e != nil {
		t.Fatal(e)
	}
	// A healthy process with the original start time cannot attest a restart.
	work := f.Agent.FileUnits[0].Compose.WorkDirectory
	containers := filepath.Join(work, "containers")
	after, e := os.ReadFile(containers)
	if e != nil {
		t.Fatal(e)
	}
	before := bytes.ReplaceAll(after, []byte("2026-01-02"), []byte("2026-01-01"))
	if bytes.Equal(after, before) {
		t.Fatal("missing restart fence")
	}
	if e = os.WriteFile(containers, before, 0600); e != nil {
		t.Fatal(e)
	}
	path = base + "/file-operations/" + id + "/reconcile"
	if r = call(t, srv.URL, "POST", path, map[string]any{}, owner, origin); r.status == 204 {
		t.Fatal("accepted old process")
	}
	if e = os.WriteFile(containers, after, 0600); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", path, map[string]any{}, owner, origin), 204)
	actions, e := os.ReadFile(filepath.Join(work, "actions"))
	if e != nil || string(actions) != "restart\n" {
		t.Fatal("unexpected redispatch", e)
	}
}

// Uses the same PostgreSQL, release-plan API, Agent and on-disk journal as the
// other integration tests, with the locally enrolled real Docker socket.
func TestProjectComposeNativeTLSDeployment(t *testing.T) {
	if os.Getenv("NT_PDR_COMPOSE_NATIVE_API") != "1" {
		t.Skip("requires isolated Linux Docker endpoint")
	}
	image := os.Getenv("NT_PDR_NODE_IMAGE")
	if !projectcompose.ValidImage(image) {
		t.Fatal("immutable test image required")
	}
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	newSpec := func(t *testing.T, project, unit string) (projectcompose.Config, *projectcompose.Client, []byte, projectrelease.HealthConfig) {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		listener.Close()
		config := projectcompose.Config{Services: []projectcompose.Service{{Name: "web", Image: image, UID: 1000, GID: 1000, CPUPercent: 100, MemoryMiB: 128, PIDs: 64, Restart: "no", Ports: []projectcompose.Port{{HostIP: "127.0.0.1", Published: port, Target: 8080, Protocol: "tcp"}}, Command: []string{"node", "-e", "require('http').createServer((q,r)=>{r.statusCode=q.url==='/health'?200:503;r.end('ready')}).listen(8080,'0.0.0.0')"}}}}
		work := t.TempDir()
		client := &projectcompose.Client{Binary: "/usr/bin/docker", Endpoint: "unix:///var/run/docker.sock", WorkDirectory: work, ConfigDirectory: work}
		t.Cleanup(func() {
			ctx, done := context.WithTimeout(context.Background(), time.Minute)
			defer done()
			if e := client.Remove(ctx, projectcompose.Identity{ProjectID: project, UnitID: unit}, "amd64", config); e != nil {
				t.Error(e)
			}
		})
		return config, client, composeFixtureZIP(t, config), projectrelease.HealthConfig{Kind: "http", Port: port, Path: "/health", ExpectedStatus: 200, TimeoutSeconds: 1, IntervalSeconds: 1, Attempts: 8}
	}
	f := fileOrComposeRunFixture(t, a, srv, owner, "native-compose", newSpec)
	base := "/api/projects/" + f.Project
	start := func(plan string, input projectrelease.FileRunInput, state, reason, actual string, revision float64) {
		input.IdempotencyKey = uuid.NewString()
		r := call(t, srv.URL, "POST", base+"/plans/"+plan+"/file-runs", input, owner, origin)
		expect(t, r, 200)
		run := base + "/file-runs/" + object(t, r)["id"].(string)
		r = call(t, srv.URL, "POST", run+"/start", map[string]any{}, owner, origin)
		if r.status != 204 {
			var journal struct {
				Records []struct{ State, Phase, Recovery string }
			}
			data, _ := os.ReadFile(filepath.Join(f.Directory, "execution.json"))
			_ = json.Unmarshal(data, &journal)
			t.Logf("expected revision %.0f local records=%+v", revision, journal.Records)
		}
		expect(t, r, 204)
		v := readTargets(t, srv, owner, run)
		if v["state"] != state || v["reason"] != reason || v["revision"] != revision {
			t.Fatal(v)
		}
		live := readTargets(t, srv, owner, run+"/compose-runtime")
		if live["state"] != actual {
			t.Fatal(live)
		}
		if revision == 1 {
			testComposeControls(t, srv, owner, base, run)
		}
	}
	start(f.Plan, f.Input, "succeeded", "", "healthy", 1)
	runtimePath := base + "/units/" + f.Unit + "/runtime"
	r := call(t, srv.URL, "GET", runtimePath, nil, owner, origin)
	expect(t, r, 200)
	var runtime projectrelease.UnitRuntime
	if err := json.Unmarshal(r.body, &runtime); err != nil {
		t.Fatal(err)
	}
	runtime.Config.Health.Path = "/bad"
	runtime.Config.Health.Attempts = 1
	expect(t, call(t, srv.URL, "PUT", runtimePath, projectrelease.RuntimeInput{Version: runtime.Unit.Version, Config: runtime.Config}, owner, origin), 204)
	r = call(t, srv.URL, "GET", base+"/plans/"+f.Plan, nil, owner, origin)
	expect(t, r, 200)
	var plan projectrelease.ReleasePlanDetail
	if err := json.Unmarshal(r.body, &plan); err != nil {
		t.Fatal(err)
	}
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "native-unhealthy", ReleaseVersionID: plan.Snapshot.ReleaseVersionID, ManifestSHA256: plan.Snapshot.ManifestSHA256, UnitID: f.Unit, UnitVersion: runtime.Unit.Version + 1, ComponentVersion: plan.Snapshot.Component.Version, EnvironmentVersion: plan.Snapshot.Environment.Version}, owner, origin)
	expect(t, r, 200)
	fixed := object(t, r)
	in := f.Input
	in.SnapshotSHA256 = fixed["snapshotSha256"].(string)
	start(fixed["id"].(string), in, "failed", "health_failed_rolled_back", "previous_healthy", 2)
}
