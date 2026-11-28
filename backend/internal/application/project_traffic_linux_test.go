//go:build linux

package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/projectrelease"
	traffic "puppeteer/backend/internal/platform/projecttraffic"
)

func TestProjectTrafficWeightedFlowAndRollback(t *testing.T) {
	f := newPlanScheduleFixture(t)
	f.success(t)
	ctx := context.Background()
	stable := readTargets(t, f.srv, f.owner, f.base+"/plans/"+f.file.Plan)
	snapshot := stable["snapshot"].(map[string]any)
	art := snapshot["artifact"].(map[string]any)
	stableSHA := art["sha256"].(string)
	greenData := projectZIP(t, "candidate.html")
	sum := sha256.Sum256(greenData)
	greenSHA := hex.EncodeToString(sum[:])
	r := uploadProjectArtifact(t, f.srv.URL, f.base+"/artifacts", f.owner, projectrelease.ArtifactInput{ComponentID: art["componentId"].(string), Version: "v2", TargetOS: "linux", TargetArch: "amd64", SHA256: greenSHA}, greenData)
	expect(t, r, 200)
	artifact := object(t, r)["id"].(string)
	cred := postID(t, f.srv, "/api/admin/credentials", credInput("green-traffic"), f.owner)
	greenAsset := postID(t, f.srv, "/api/admin/assets", assetInput("green-traffic", cred, ""), f.owner)
	unit := f.base + "/units/" + f.file.Unit
	postID(t, f.srv, unit+"/targets", map[string]any{"assetId": greenAsset, "version": 5}, f.owner)
	root := t.TempDir()
	if e := os.Chmod(root, 0700); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, f.srv.URL, "PUT", unit+"/runtime", projectrelease.RuntimeInput{Version: 6, Config: &projectrelease.RuntimeConfig{Health: projectrelease.HealthConfig{Kind: "none"}, Deployment: &projectrelease.DeploymentConfig{Directory: root, RetainVersions: 3}}}, f.owner, origin), 204)
	expect(t, call(t, f.srv.URL, "PUT", unit+"/artifact", projectrelease.UnitArtifactInput{Version: 7, ArtifactID: artifact, SHA256: greenSHA}, f.owner, origin), 204)
	version := object(t, call(t, f.srv.URL, "POST", f.base+"/versions", projectrelease.ReleaseVersionInput{Name: "v2", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: greenSHA}}}, f.owner, origin))
	plan := postID(t, f.srv, f.base+"/plans", projectrelease.ReleasePlanInput{Name: "candidate", UnitID: f.file.Unit, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string), UnitVersion: 8, ComponentVersion: 1, EnvironmentVersion: 1}, f.owner)
	detail := readTargets(t, f.srv, f.owner, f.base+"/plans/"+plan)
	green := enrolledProbeAgent(t, f.srv, f.owner)
	green.ProbeAssetID = greenAsset
	green.FileUnits = []agent.FileUnit{{ProjectID: f.file.Project, UnitID: f.file.Unit, Root: root}}
	if e := f.app.bindAgentProbe(ctx, f.file.Actor, green.AgentID, greenAsset, 1, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	if e := agent.InitFileUnits(ctx, green); e != nil {
		t.Fatal(e)
	}
	startProbeAgent(t, green)
	run := postID(t, f.srv, f.base+"/plans/"+plan+"/file-runs", projectrelease.FileRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: detail["snapshotSha256"].(string), AssetID: greenAsset}, f.owner)
	token := uuid.NewString() + uuid.NewString()
	tokenSHA := sha256.Sum256([]byte(token))
	b := traffic.Binding{ID: uuid.NewString(), Project: f.file.Project, Plan: plan, Blue: f.file.Asset, Green: greenAsset, Snapshot: detail["snapshotSha256"].(string), TokenDigest: hex.EncodeToString(tokenSHA[:]), Policy: traffic.Policy{MinRequests: 2, MaxErrorPercent: 10, MaxLatencyMS: 2500, ObserveSeconds: 5}}
	raw, _ := json.Marshal([]traffic.Binding{b})
	configPath := filepath.Join(t.TempDir(), "routes.json")
	if e := os.WriteFile(configPath, raw, 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("NT_RELEASE_TRAFFIC_ROUTES_FILE", configPath)
	attested := func(sha string, fail *atomic.Bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ready" {
				w.Header().Set("X-NT-Release-Artifact", sha)
				return
			}
			if fail != nil && fail.Load() {
				w.WriteHeader(503)
			}
			io.WriteString(w, sha)
		}))
	}
	var fail atomic.Bool
	blueWeb := attested(stableSHA, nil)
	defer blueWeb.Close()
	greenWeb := attested(greenSHA, &fail)
	defer greenWeb.Close()
	router, e := traffic.NewRouter(traffic.Upstream{URL: blueWeb.URL, HealthPath: "/ready", Artifact: stableSHA}, traffic.Upstream{URL: greenWeb.URL, HealthPath: "/ready", Artifact: greenSHA})
	if e != nil {
		t.Fatal(e)
	}
	gateway := httptest.NewServer(router)
	defer gateway.Close()
	path := f.base + "/plans/" + plan + "/traffic"
	instance := uuid.NewString()
	var seq int64
	sync := func(auth string, status int) traffic.Command {
		t.Helper()
		seq++
		report := trafficSync{Report: router.Report(ctx, instance, seq), Blue: b.Blue, Green: b.Green, Snapshot: b.Snapshot, BlueArtifact: stableSHA, GreenArtifact: greenSHA}
		raw, _ := json.Marshal(report)
		req, _ := http.NewRequest("POST", f.srv.URL+"/api/release-traffic/"+b.ID+"/sync", bytes.NewReader(raw))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+auth)
		resp, e := f.srv.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != status {
			t.Fatalf("sync status %d want %d %s", resp.StatusCode, status, body)
		}
		var cmd traffic.Command
		if status == 200 {
			if e = json.Unmarshal(body, &cmd); e != nil {
				t.Fatal(e)
			}
			if e = router.Apply(cmd, time.Now().Add(traffic.Lease)); e != nil {
				t.Fatal(e)
			}
		}
		return cmd
	}
	update := func(action string, v int64, weight, code int) {
		t.Helper()
		expect(t, call(t, f.srv.URL, "POST", path, map[string]any{"action": action, "version": v, "weight": weight, "routeId": b.ID}, f.owner, origin), code)
	}
	settle := func() {
		t.Helper()
		sync(token, 200)
		f.exec(t, "UPDATE release_traffic_routes SET applied_at=now()-interval '10 seconds' WHERE id=$1", b.ID)
	}
	send := func(n int) int {
		t.Helper()
		count := 0
		for range n {
			resp, e := gateway.Client().Get(gateway.URL)
			if e != nil {
				t.Fatal(e)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if string(body) == greenSHA {
				count++
			} else if string(body) != stableSHA {
				t.Fatal("unknown upstream")
			}
		}
		return count
	}
	sync(strings.Repeat("z", 48), 403)
	sync(token, 200)
	settle()
	update("shift", 1, 25, 409) // green is still only queued.
	expect(t, call(t, f.srv.URL, "POST", f.base+"/file-runs/"+run+"/start", map[string]any{}, f.owner, origin), 204)
	update("shift", 1, 25, 200)
	update("shift", 1, 100, 409)
	if sync(token, 200).Weight != 25 || send(40) != 10 {
		t.Fatal("25% shift failed")
	}
	settle()
	update("shift", 2, 100, 200)
	if sync(token, 200).Weight != 100 || send(5) != 5 {
		t.Fatal("cutover failed")
	}
	update("finish", 3, 0, 409)
	settle()
	update("finish", 3, 0, 200)
	sync(token, 200)
	fail.Store(true)
	send(5)
	if sync(token, 200).Weight != 0 || send(5) != 0 {
		t.Fatal("gate did not restore blue")
	}
	last := readTargets(t, f.srv, f.owner, path)["items"].([]any)[0].(map[string]any)
	if last["state"] != "rolled_back" || last["reason"] != "error_rate" {
		t.Fatal(last)
	}
	history := last["history"].([]any)
	if len(history) != 4 || history[0].(map[string]any)["reason"] != "error_rate" {
		t.Fatal(history)
	}
	fail.Store(false)
	settle()
	update("shift", 5, 100, 200)
	update("rollback", 6, 0, 200)
	if sync(token, 200).Weight != 0 || send(5) != 0 {
		t.Fatal("cancelled cutover reached green")
	}
	oldInstance := instance
	instance = uuid.NewString()
	sync(token, 409)
	instance = oldInstance
	role := postID(t, f.srv, "/api/admin/roles", map[string]any{"name": "traffic viewer", "permissions": []string{"project.manage"}}, f.owner)
	postID(t, f.srv, "/api/admin/users", userInput("traffic-viewer", []string{role}, nil), f.owner)
	viewer := loginAs(t, f.srv, "traffic-viewer")
	denied := call(t, f.srv.URL, "POST", path, map[string]any{"action": "shift", "version": 7, "weight": 100, "routeId": b.ID}, viewer, origin)
	if denied.status != 403 && denied.status != 404 {
		t.Fatal("unauthorized traffic control", denied.status)
	}
	var count int
	if e := f.pool.QueryRow(ctx, "SELECT count(*) FROM release_traffic_events WHERE route_id=$1", b.ID).Scan(&count); e != nil || count != 6 {
		t.Fatal(count, e)
	}
	settle()
	update("shift", 7, 25, 200)
	if sync(token, 200).Weight != 25 {
		t.Fatal("route did not resume")
	}
	if e := f.app.QuarantineRestoredState(ctx, "traffic-fixture-restore"); e != nil {
		t.Fatal(e)
	}
	if sync(token, 200).Weight != 0 || send(5) != 0 {
		t.Fatal("restored controller retained candidate traffic")
	}
	if e := f.pool.QueryRow(ctx, "SELECT count(*) FROM release_traffic_events WHERE route_id=$1 AND action='restore' AND reason='restored_requires_review' AND weight=0", b.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal("missing restore evidence", count, e)
	}
}
