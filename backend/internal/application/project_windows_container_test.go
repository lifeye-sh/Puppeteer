package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/hashicorp/yamux"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/connectivity/agentwire"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/wincontainer"
	"strings"
	"testing"
	"time"
)

// The isolated peer uses the actual device enrollment, TLS, multiplexing and
// bounded wire frames. Kernel/image behavior is tested separately on Windows.
func containerTestPeer(t *testing.T, srv *httptest.Server, c agent.Config, scope wincontainer.Scope) {
	t.Helper()
	ctx, done := context.WithCancel(context.Background())
	headers := http.Header{}
	agent.DeviceAuth(headers, c)
	url, e := c.URL()
	if e != nil {
		t.Fatal(e)
	}
	ws, _, e := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: headers, HTTPClient: srv.Client(), Subprotocols: []string{agentwire.Protocol}})
	if e != nil {
		done()
		t.Fatal(e)
	}
	mux, e := yamux.Client(websocket.NetConn(ctx, ws, websocket.MessageBinary), agentwire.MuxConfig())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { done(); mux.Close(); ws.CloseNow() })
	control, e := mux.OpenStream()
	if e != nil {
		t.Fatal(e)
	}
	payload, _ := json.Marshal(map[string]any{"capabilities": []string{projectrunner.ProbeStream, wincontainer.Stream}, "probeAssetId": c.ProbeAssetID, "probePlatform": projectrunner.Platform{OS: "windows", Architecture: "amd64"}, "windowsContainerUnits": []wincontainer.Scope{scope}})
	if e = agentwire.WriteJSON(control, agentwire.Control{V: 1, Type: "hello", ID: "hello", Payload: payload}); e != nil {
		t.Fatal(e)
	}
	var ack agentwire.Control
	if e = agentwire.ReadJSON(control, &ack); e != nil || ack.Type != "hello_ack" {
		t.Fatal("hello", e)
	}
	go func() {
		for {
			stream, e := mux.AcceptStream()
			if e != nil {
				return
			}
			raw, e := projectrunner.ReadProbeFrame(stream)
			var m wincontainer.Message
			if e == nil && json.Unmarshal(raw, &m) == nil && m.Valid(time.Now()) && m.Scope == scope && m.Epoch == ack.Epoch && m.AssetID == c.ProbeAssetID && m.AgentID == c.AgentID {
				reason := "healthy"
				if m.Action == "check" {
					reason = "compatible"
				}
				_ = projectrunner.WriteProbeFrame(stream, wincontainer.Receipt{RunID: m.RunID, QueryID: m.QueryID, State: "succeeded", Reason: reason, HostBuild: "20348", ImageBuild: "10.0.20348.1"})
			}
			stream.Close()
		}
	}()
}
func TestWindowsContainerPlanAndAgentAPI(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, s := r02Server(t, false)
	ctx := context.Background()
	cookie := loginAs(t, s, "accept-admin")
	p, _, asset, env, _, original, _ := windowsPlanFixture(t, s, cookie, false)
	base := "/api/projects/" + p
	component := original["snapshot"].(map[string]any)["artifact"].(map[string]any)["componentId"].(string)
	fields := unitInput(component, env)
	fields["slug"], fields["targetOS"], fields["mode"] = "container", "windows", "windows-container"
	unit := postID(t, s, base+"/units", fields, cookie)
	scope := wincontainer.Scope{ProjectID: p, UnitID: unit, Repository: "example.test/catalog/app"}
	manifest := wincontainer.Manifest{Format: "nt-windows-container-v1", Image: scope.Repository + "@sha256:" + strings.Repeat("d", 64), Isolation: "process"}
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	entry, e := z.Create("windows-container.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.NewEncoder(entry).Encode(manifest); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(archive.Bytes())
	digest := hex.EncodeToString(sum[:])
	upload := uploadProjectArtifact(t, s.URL, base+"/artifacts", cookie, projectrelease.ArtifactInput{ComponentID: component, Version: "1.3.0", TargetOS: "windows", TargetArch: "amd64", SHA256: digest}, archive.Bytes())
	expect(t, upload, 200)
	artifact := object(t, upload)["id"].(string)
	path := base + "/units/" + unit
	expect(t, call(t, s.URL, "PUT", path+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: digest, Version: 1}, cookie, origin), 204)
	postID(t, s, path+"/targets", map[string]any{"assetId": asset, "version": 2}, cookie)
	v := object(t, call(t, s.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "containers", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: digest}}}, cookie, origin))
	plan := postID(t, s, base+"/plans", projectrelease.ReleasePlanInput{Name: "container-v1", UnitID: unit, ReleaseVersionID: v["id"].(string), ManifestSHA256: v["manifestSha256"].(string), UnitVersion: 3, ComponentVersion: 1, EnvironmentVersion: 1}, cookie)
	endpoint := base + "/plans/" + plan + "/windows-containers?assetId=" + asset
	expect(t, call(t, s.URL, "GET", endpoint, nil, nil, origin), 401)
	if list := readTargets(t, s, cookie, endpoint); list["agentReady"] != false {
		t.Fatal(list)
	}
	token := call(t, s.URL, "POST", "/api/admin/agent-registration-tokens", map[string]any{"name": "container-agent", "networkScope": map[string]any{"cidrs": []string{"127.0.0.1/32"}, "ports": []int{22}}}, cookie, origin)
	expect(t, token, 201)
	enrolled := call(t, s.URL, "POST", "/api/agent/v1/enroll", connectivity.Enrollment{RegistrationToken: object(t, token)["token"].(string), Name: "container-agent", OS: "windows", Arch: "amd64", Version: "pdr20-test"}, nil, "")
	expect(t, enrolled, 201)
	info := object(t, enrolled)
	var actor string
	if e = pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, p).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	device := agent.Config{Endpoint: s.URL, AgentID: info["agentId"].(string), DeviceKey: info["deviceKey"].(string), ProbeAssetID: asset}
	if e = a.bindAgentProbe(ctx, actor, device.AgentID, asset, 1, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	containerTestPeer(t, s, device, scope)
	if list := readTargets(t, s, cookie, endpoint); list["agentReady"] != true {
		t.Fatal(list)
	}
	post := func(action, id string, want int) map[string]any {
		t.Helper()
		resp := call(t, s.URL, "POST", endpoint, map[string]string{"action": action, "runId": id}, cookie, origin)
		expect(t, resp, want)
		if want == 200 {
			return object(t, resp)
		}
		return nil
	}
	post("check", uuid.NewString(), 200)
	id := uuid.NewString()
	result := post("deploy", id, 200)
	if result["state"] != "succeeded" {
		t.Fatal(result)
	}
	for _, action := range []string{"deploy", "resume"} {
		if post(action, id, 200)["id"] != id {
			t.Fatal("lost idempotency")
		}
	}
	post("rollback", uuid.NewString(), 409)
	post("deploy", uuid.NewString(), 200)
	post("rollback", uuid.NewString(), 200)
	list := readTargets(t, s, cookie, endpoint)
	if len(list["items"].([]any)) != 4 {
		t.Fatal(list)
	}
	var busy bool
	if e = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM release_asset_reservations WHERE asset_id=$1)`, asset).Scan(&busy); e != nil || busy {
		t.Fatal("reservation leaked", e)
	}
}
