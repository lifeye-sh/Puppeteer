//go:build windows

package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectscm"
	job "puppeteer/backend/internal/platform/projectwindowsjob"
	"puppeteer/backend/internal/platform/winprivate"
)

func TestProjectWindowsServiceLiveAPI(t *testing.T) {
	designated := os.Getenv("NT_PDR_SCM_PILOT")
	if designated == "" || !strings.EqualFold(designated, os.Getenv("COMPUTERNAME")) {
		t.Skip("requires designated Windows SCM pilot")
	}
	if e := winprivate.RequireLocalSystem(); e != nil {
		t.Fatal(e)
	}
	bin, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	sample, e := os.ReadFile(filepath.Join(filepath.Dir(bin), "sample.exe"))
	if e != nil {
		t.Fatal(e)
	}
	level := slog.SetLogLoggerLevel(slog.LevelDebug)
	defer slog.SetLogLoggerLevel(level)
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p := postID(t, srv, "/api/projects", map[string]any{"slug": "windows-scm-api", "name": "Windows SCM API"}, owner)
	base := "/api/projects/" + p
	component := postID(t, srv, base+"/components", componentInput(), owner)
	env := postID(t, srv, base+"/environments", environmentInput(), owner)
	unit := unitInput(component, env)
	unit["targetOS"], unit["mode"] = "windows", "windows-service"
	u := postID(t, srv, base+"/units", unit, owner)
	c := enrolledProbeAgent(t, srv, owner)
	credential := postID(t, srv, "/api/admin/credentials", credInput("scm-pilot"), owner)
	asset := postID(t, srv, "/api/admin/assets", assetInput("scm-pilot", credential, ""), owner)
	c.ProbeAssetID = asset
	var actor string
	if e = a.db.Row(t.Context(), "SELECT owner_id FROM release_projects WHERE id=$1", p).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	if e = a.bindAgentProbe(t.Context(), actor, c.AgentID, asset, 1, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	stem := filepath.Join(os.Getenv("SystemDrive")+string(filepath.Separator), "NT-PDR SCM 验收 "+u)
	private, public := stem+"-private", stem+"-public"
	if e = (winprivate.MachineStore{}).CreateDirectory(private); e != nil {
		t.Fatal(e)
	}
	if e = winprivate.CreatePublicationRoot(public); e != nil {
		t.Fatal(e)
	}
	scope, e := job.ReserveScope(t.Context(), projectfilejob.Owner{ProjectID: p, UnitID: u, TargetID: asset, RunnerID: c.AgentID}, "pilot", public, strings.Repeat("a", 64), "LocalService")
	if e != nil {
		t.Fatal(e)
	}
	scope.WrapperExecutable = ""
	scope.WrapperSHA256 = ""
	scope.NativeExecutable = "sample.exe"
	scope.NativeWorkingDirectory, e = windows.GetSystemDirectory()
	if e != nil {
		t.Fatal(e)
	}
	c.WindowsServiceUnits = []agent.WindowsServiceUnit{{Root: private, Scope: scope, AllowServiceExecution: true}}
	if e = agent.ProvisionWindowsServiceUnits(t.Context(), c, nil); e != nil {
		t.Fatal(e)
	}
	svcName := (projectscm.Identity{ProjectID: p, UnitID: u, Name: "pilot"}).ServiceName()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		m, e := mgr.Connect()
		if e != nil {
			t.Error(e)
			return
		}
		defer m.Disconnect()
		service, e := m.OpenService(svcName)
		if errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return
		}
		if e != nil {
			t.Error(e)
			return
		}
		defer service.Close()
		root, e := os.OpenRoot(private)
		if e != nil {
			t.Error(e)
			return
		}
		defer root.Close()
		j, e := job.Inspect(ctx, root, scope)
		if e != nil || len(j.Records) == 0 {
			t.Error("no owned release to verify during SCM cleanup", e)
			return
		}
		r := j.Records[len(j.Records)-1]
		for _, v := range []*job.Version{r.Installed, &r.Request.Desired} {
			if v == nil {
				continue
			}
			if _, e = projectscm.Inspect(ctx, v.Spec); e != nil {
				continue
			}
			if _, e = projectscm.Stop(ctx, v.Spec); e != nil {
				t.Error(e)
				return
			}
			if e = service.Delete(); e != nil {
				t.Error(e)
			}
			return
		}
		t.Error("service ownership drift during cleanup")
	})
	startProbeAgent(t, c)
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	config := &projectrelease.RuntimeConfig{Process: &projectrelease.ProcessConfig{Executable: filepath.Join(public, "sample.exe"), WorkingDirectory: scope.NativeWorkingDirectory, Arguments: []string{"--fixture", svcName, strconv.Itoa(port), "api-ready"}, StartTimeoutSeconds: 30, StopTimeoutSeconds: 10}, Deployment: &projectrelease.DeploymentConfig{Directory: public, RetainVersions: 2, WindowsService: &projectrelease.WindowsServiceConfig{Name: "pilot", DisplayName: "Next Terminal pilot", Account: "LocalService", StartMode: "manual"}}, Health: projectrelease.HealthConfig{Kind: "http", Path: "/health", Port: port, ExpectedStatus: 200, Attempts: 3, TimeoutSeconds: 2, IntervalSeconds: 2}}
	req := func(method, path string, in any) result { return call(t, srv.URL, method, path, in, owner, origin) }
	artifact := func(version string) (string, string, map[string]any) {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for _, f := range []struct {
			name string
			body []byte
		}{{"sample.exe", sample}, {"version.txt", []byte(version)}} {
			w, e := z.Create(f.name)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = w.Write(f.body); e != nil {
				t.Fatal(e)
			}
		}
		if e = z.Close(); e != nil {
			t.Fatal(e)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))
		r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: component, Version: version, TargetOS: "windows", TargetArch: "amd64", SHA256: sum}, b.Bytes())
		expect(t, r, 200)
		id := object(t, r)["id"].(string)
		r = req("POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: version, Items: []projectrelease.VersionArtifactInput{{ArtifactID: id, SHA256: sum}}})
		expect(t, r, 200)
		return id, sum, object(t, r)
	}
	plan := func(name string, unitVersion int64, version map[string]any) map[string]any {
		r := req("POST", base+"/plans", projectrelease.ReleasePlanInput{Name: name, UnitID: u, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string), UnitVersion: unitVersion, ComponentVersion: 1, EnvironmentVersion: 1})
		expect(t, r, 200)
		return object(t, r)
	}
	publish := func(plan map[string]any, state, healthy string, revision int) string {
		t.Helper()
		s := plan["snapshotSha256"].(string)
		path := base + "/plans/" + plan["id"].(string)
		r := req("POST", path+"/windows-compatibility", map[string]any{"snapshotSha256": s, "assetId": asset})
		expect(t, r, 200)
		if object(t, r)["compatible"] != true {
			t.Fatalf("incompatible plan: %s", r.body)
		}
		in := projectrelease.ServiceRunInput{AssetID: asset, SnapshotSHA256: s, IdempotencyKey: uuid.NewString()}
		path += "/windows-runs"
		r = req("POST", path, in)
		expect(t, r, 200)
		id := object(t, r)["id"].(string)
		r = req("POST", path, in)
		expect(t, r, 200)
		if object(t, r)["id"] != id {
			t.Fatal("release duplicated")
		}
		r = req("GET", path, nil)
		expect(t, r, 200)
		var history struct {
			Items []windowsRunView `json:"items"`
		}
		decodeTest(t, r.body, &history)
		if len(history.Items) != 1 {
			t.Fatalf("issued release has %d history items", len(history.Items))
		}
		if history.Items[0].State != state || history.Items[0].Revision == nil || *history.Items[0].Revision != int64(revision) || history.Items[0].CurrentSHA256 != healthy {
			reportWindowsPilotState(t, a, id, private, scope)
			t.Fatalf("release state=%s revision=%v current=%s expected %s reason=%s", history.Items[0].State, history.Items[0].Revision, history.Items[0].CurrentSHA256, healthy, history.Items[0].Reason)
		}
		return id
	}
	a1, sha1, v1 := artifact("api-1")
	expect(t, req("PUT", base+"/units/"+u+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: a1, SHA256: sha1, Version: 1}), 204)
	expect(t, req("PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 2, Config: config}), 204)
	postID(t, srv, base+"/units/"+u+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	first := publish(plan("stage-one", 4, v1), "succeeded", sha1, 1)
	run := base + "/windows-runs/" + first
	for _, action := range []string{"stop", "start", "restart"} {
		in := projectrelease.ServiceOperationInput{Action: action, IdempotencyKey: uuid.NewString()}
		r := req("POST", run+"/operations", in)
		expect(t, r, 200)
		id := object(t, r)["id"].(string)
		r = req("POST", run+"/operations", in)
		expect(t, r, 200)
		if object(t, r)["id"] != id {
			t.Fatal("duplicated independent operation")
		}
		r = req("GET", run+"/operations", nil)
		expect(t, r, 200)
		var h struct {
			Items []projectrelease.WindowsOperation
		}
		decodeTest(t, r.body, &h)
		if len(h.Items) == 0 || h.Items[0].ID != id || h.Items[0].State != "succeeded" {
			t.Fatal("independent operation outcome", h.Items)
		}
		r = req("GET", run+"/runtime", nil)
		expect(t, r, 200)
		want := "running"
		if action == "stop" {
			want = "stopped"
		}
		if object(t, r)["state"] != want {
			t.Fatal("SCM runtime mismatch", action)
		}
	}
	expect(t, req("GET", run+"/logs", nil), 200)
	a2, sha2, v2 := artifact("api-2")
	expect(t, req("PUT", base+"/units/"+u+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: a2, SHA256: sha2, Version: 4}), 204)
	publish(plan("stage-two", 5, v2), "succeeded", sha2, 2)
	config.Health.ExpectedStatus = 201
	expect(t, req("PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 5, Config: config}), 204)
	publish(plan("stage-bad", 6, v2), "failed", sha2, 3)
	config.Health.ExpectedStatus = 200
	expect(t, req("PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 6, Config: config}), 204)
	r := req("GET", run+"/rollback-plan", nil)
	expect(t, r, 200)
	var preview projectrelease.ServiceRollbackInfo
	decodeTest(t, r.body, &preview)
	if preview.CurrentRevision != 3 || preview.SourceRevision != 1 || preview.ArtifactSHA256 != sha1 {
		t.Fatal("rollback preview", preview)
	}
	r = req("POST", run+"/rollback-plan", projectrelease.ServiceRollbackInput{IdempotencyKey: uuid.NewString(), UnitVersion: preview.UnitVersion, CurrentRevision: preview.CurrentRevision})
	expect(t, r, 200)
	final := publish(object(t, r), "succeeded", sha1, 4)
	t.Logf("Windows SCM via release API, signed-in user and TLS Agent: initial %s rollback %s unit %s revisions 1/2/3/4", first, final, u)
}

// Only immutable IDs, timestamps, state labels and deterministic step names
// are emitted. The scope, request and service command line stay private.
func reportWindowsPilotState(t *testing.T, a *App, id, private string, scope job.Scope) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var database, issued, deadline time.Time
	var saved bool
	var raw []byte
	e := a.db.Row(ctx, "SELECT clock_timestamp(),started_at,deadline,prepared IS NOT NULL,preparation FROM release_windows_runs WHERE id=$1", id).Scan(&database, &issued, &deadline, &saved, &raw)
	t.Logf("run=%s local=%s database=%s issued=%s deadline=%s preparation_saved=%t database_read=%s", id, time.Now().UTC(), database.UTC(), issued.UTC(), deadline.UTC(), saved, job.DiagnosticClass(e))
	if e != nil {
		return
	}
	var query job.PreparationQuery
	if json.Unmarshal(raw, &query) != nil || query.Validate(scope) != nil {
		t.Log("stored binding invalid")
		return
	}
	root, e := os.OpenRoot(private)
	if e != nil {
		t.Log("private root", job.DiagnosticClass(e))
		return
	}
	defer root.Close()
	status, e := job.InspectPreparation(ctx, root, scope, query, func(c context.Context) error { return c.Err() })
	t.Logf("local preparation state=%s phase=%s started=%s finished=%v read=%s", status.State, status.Phase, status.StartedAt, status.FinishedAt, job.DiagnosticClass(e))
	j, e := job.Inspect(ctx, root, scope)
	t.Logf("execution records=%d read=%s", len(j.Records), job.DiagnosticClass(e))
	for _, r := range j.Records {
		if r.Request.Files.Binding.RunID == id {
			t.Logf("local execution state=%s reason=%s steps=%v", r.State, r.Reason, r.Steps)
		}
	}
}
