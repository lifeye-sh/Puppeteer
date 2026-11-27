//go:build windows

package application

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectiis"
	"puppeteer/backend/internal/platform/winprivate"
)

// This opt-in test runs the control plane, a TLS-connected Agent and real IIS
// on the explicitly selected Windows pilot, with a disposable PostgreSQL schema.
func TestProjectIISLiveAPI(t *testing.T) {
	if os.Getenv("NT_PDR_IIS_PILOT") == "" || !strings.EqualFold(os.Getenv("NT_PDR_IIS_PILOT"), os.Getenv("COMPUTERNAME")) {
		t.Skip("requires a designated IIS test asset")
	}
	if err := winprivate.RequireLocalSystem(); err != nil {
		t.Fatal(err)
	}
	oldLevel := slog.SetLogLoggerLevel(slog.LevelDebug)
	defer slog.SetLogLoggerLevel(oldLevel)
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02ServerWithPool(t, false, releaseClockSkewPool(t))
	owner := loginAs(t, srv, "accept-admin")
	p := postID(t, srv, "/api/projects", map[string]any{"slug": "iis-pilot", "name": "IIS pilot"}, owner)
	base := "/api/projects/" + p
	entry := componentInput()
	entry["kind"], entry["runtime"] = "static", "static"
	component := postID(t, srv, base+"/components", entry, owner)
	environment := postID(t, srv, base+"/environments", environmentInput(), owner)
	unit := unitInput(component, environment)
	unit["targetOS"], unit["mode"] = "windows", "iis-static"
	u := postID(t, srv, base+"/units", unit, owner)
	c := enrolledProbeAgent(t, srv, owner)
	credential := postID(t, srv, "/api/admin/credentials", credInput("iis-pilot"), owner)
	asset := postID(t, srv, "/api/admin/assets", assetInput("iis-pilot", credential, ""), owner)
	c.ProbeAssetID = asset
	var actor string
	if e := a.db.Row(t.Context(), "SELECT owner_id FROM release_projects WHERE id=$1", p).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	if e := a.bindAgentProbe(t.Context(), actor, c.AgentID, asset, 1, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	stem := filepath.Join(os.Getenv("SystemDrive")+string(filepath.Separator), "NT-PDR-IIS-"+u)
	private, public := stem+"-private", stem+"-public"
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if e = listener.Close(); e != nil {
		t.Fatal(e)
	}
	binding := projectiis.Binding{Protocol: "http", IPAddress: "127.0.0.1", Port: port, Hostname: "release.test"}
	scope := projectiis.Scope{Mode: "iis-static", Site: projectiis.Spec{Identity: projectiis.Identity{ProjectID: p, UnitID: u, SiteName: "pilot", PoolName: "pilot"}, PhysicalPath: public, ManagedRuntimeVersion: "none", PipelineMode: "Integrated", Bindings: []projectiis.Binding{binding}}}
	c.FileUnits = []agent.FileUnit{{ProjectID: p, UnitID: u, Root: private, IIS: &scope}}
	if e = agent.ProvisionIISUnits(t.Context(), c); e != nil {
		t.Fatal("provision IIS unit", e)
	}
	startProbeAgent(t, c)
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, e := w.Create("health.txt")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("ready")); e != nil {
		t.Fatal(e)
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: component, Version: "pilot-1", TargetOS: "windows", TargetArch: "amd64", SHA256: sum}, buf.Bytes())
	expect(t, r, 200)
	art := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: art, SHA256: sum, Version: 1}, owner, origin), 204)
	config := projectrelease.RuntimeConfig{Deployment: &projectrelease.DeploymentConfig{Directory: public, RetainVersions: 2, IIS: &projectrelease.IISConfig{SiteName: "pilot", ApplicationPool: "pilot", ManagedRuntimeVersion: "none", PipelineMode: "Integrated", Bindings: []projectrelease.IISBinding{projectrelease.IISBinding(binding)}}}, Health: projectrelease.HealthConfig{Kind: "http", Port: port, Path: "/health.txt", ExpectedStatus: 200, Attempts: 10, TimeoutSeconds: 2, IntervalSeconds: 2}}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 2, Config: &config}, owner, origin), 204)
	postID(t, srv, base+"/units/"+u+"/targets", map[string]any{"assetId": asset, "version": 3}, owner)
	r = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "pilot-1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: art, SHA256: sum}}}, owner, origin)
	expect(t, r, 200)
	version := object(t, r)
	r = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "iis-live", UnitID: u, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 1}, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	path := base + "/plans/" + plan["id"].(string) + "/file-runs"
	in := projectrelease.FileRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: asset}
	r = call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	r = call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, r, 200)
	if object(t, r)["id"] != id {
		t.Fatal("run identity changed")
	}
	path = base + "/file-runs/" + id
	r = call(t, srv.URL, "POST", path+"/start", map[string]any{}, owner, origin)
	if r.status != 204 {
		detail := call(t, srv.URL, "GET", path, nil, owner, origin)
		t.Logf("release state=%v reason=%v", object(t, detail)["state"], object(t, detail)["reason"])
	}
	expect(t, r, 204)
	r = call(t, srv.URL, "GET", path, nil, owner, origin)
	expect(t, r, 200)
	v := object(t, r)
	if v["state"] != "succeeded" || v["revision"] != float64(1) {
		t.Fatal("release result", v["state"], v["revision"])
	}
	expect(t, call(t, srv.URL, "GET", path+"/iis-runtime", nil, owner, origin), 200)
	expect(t, call(t, srv.URL, "GET", path+"/compose-runtime", nil, owner, origin), 409)
	for i, action := range []string{"stop", "start", "restart", "stop"} {
		offset := []int{-2, 2, -2, 2}[i]
		setReleaseDBClockOffset(t, pool, offset)
		t.Logf("IIS operation %d action=%s db_clock_offset_seconds=%d", i+1, action, offset)
		input := map[string]string{"action": action, "idempotencyKey": uuid.NewString()}
		r = call(t, srv.URL, "POST", path+"/operations", input, owner, origin)
		expect(t, r, 200)
		operation := object(t, r)["id"]
		r = call(t, srv.URL, "POST", path+"/operations", input, owner, origin)
		expect(t, r, 200)
		if object(t, r)["id"] != operation {
			t.Fatal("duplicated operation")
		}
		history := call(t, srv.URL, "GET", path+"/operations", nil, owner, origin)
		expect(t, history, 200)
		ops := object(t, history)["items"].([]any)
		var state, reason any
		for _, raw := range ops {
			row := raw.(map[string]any)
			if row["id"] == operation {
				state, reason = row["state"], row["reason"]
				break
			}
		}
		if state != "succeeded" {
			t.Fatalf("IIS %s did not finish: state=%v reason=%v db_clock_offset_seconds=%d", action, state, reason, offset)
		}
		r = call(t, srv.URL, "GET", path+"/iis-runtime", nil, owner, origin)
		expect(t, r, 200)
		want := "healthy"
		if action == "stop" {
			want = "stopped"
		}
		if object(t, r)["state"] != want {
			t.Fatal("unexpected IIS state after", action, object(t, r)["state"])
		}
	}
	t.Logf("IIS release via API and TLS agent project=%s unit=%s run=%s artifact=%s", p, u, id, sum)
}
