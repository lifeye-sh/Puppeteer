package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projecthostprep"
)

func TestProjectSharedHostPreparation(t *testing.T) {
	if os.Getenv("NT_PDR_DISPOSABLE_HOST_PREP") != "1" {
		t.Skip("disposable Debian container required")
	}
	if _, e := os.Stat("/.dockerenv"); e != nil || os.Geteuid() != 0 {
		t.Fatal("require disposable root container")
	}
	if exec.Command("/usr/bin/dpkg-query", "-W", "nodejs").Run() == nil {
		t.Fatal("test package name must be unused")
	}
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "host-review", "permissions": []string{"project.manage"}}, owner)
	reviewerID := postID(t, srv, "/api/admin/users", userInput("host-review", []string{role}, nil), owner)
	reviewer := loginAs(t, srv, "host-review")
	f := planFixture(t, srv, owner, "shared-host")
	base := "/api/projects/" + f.Project
	addProjectMember(t, srv, owner, f.Project, "host-review", "viewer")
	postID(t, srv, "/api/admin/grants", map[string]any{"userId": reviewerID, "resourceId": f.Asset}, owner)
	policy := map[string]any{"configure": []string{}, "deploy": []string{}, "approve": []string{reviewerID}, "operate": []string{}, "requireApproval": true}
	expect(t, call(t, srv.URL, "PUT", base+"/environments/"+f.Environment+"/access-policy", map[string]any{"version": 2, "policy": policy}, owner, origin), 200)
	f.Input.EnvironmentVersion = 3
	plan := postID(t, srv, base+"/plans", f.Input, owner)
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	pkg := t.TempDir()
	if e := os.Mkdir(filepath.Join(pkg, "DEBIAN"), 0755); e != nil {
		t.Fatal(e)
	}
	meta := "Package: nodejs\nVersion: 1.0+pdrtest\nArchitecture: all\nMaintainer: Fixture <local@example.invalid>\nDescription: disposable test package with no maintainer scripts\n"
	if e := os.WriteFile(filepath.Join(pkg, "DEBIAN", "control"), []byte(meta), 0644); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "package.deb")
	if raw, e := exec.Command("/usr/bin/dpkg-deb", "--build", pkg, path).CombinedOutput(); e != nil {
		t.Fatal(e, string(raw))
	}
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(b)
	sha := hex.EncodeToString(sum[:])
	if e = os.Rename(path, filepath.Join(dir, sha+".deb")); e != nil {
		t.Fatal(e)
	}
	c := enrolledProbeAgent(t, srv, owner)
	c.ProbeAssetID = f.Asset
	scope := projecthostprep.Scope{ProjectID: f.Project, UnitID: f.Unit, Kind: "debian-runtime", Package: "nodejs", Version: "1.0+pdrtest", SHA256: sha}
	c.HostPreparations = []projecthostprep.Local{{Directory: dir, Scope: scope}}
	var actor string
	if e = pool.QueryRow(context.Background(), "SELECT owner_id FROM release_projects WHERE id=$1", f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	if e = a.bindAgentProbe(t.Context(), actor, c.AgentID, f.Asset, 1, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	stop := startProbeAgent(t, c)
	defer stop()
	list := base + "/plans/" + plan + "/targets/" + f.Asset + "/host-preparations"
	v := call(t, srv.URL, "GET", list, nil, owner, origin)
	expect(t, v, 200)
	if len(object(t, v)["sources"].([]any)) != 1 {
		t.Fatal("missing local source")
	}
	req := map[string]any{"scope": scope, "idempotencyKey": uuid.NewString()}
	expect(t, call(t, srv.URL, "POST", list, req, reviewer, origin), 403)
	v = call(t, srv.URL, "POST", list, req, owner, origin)
	expect(t, v, 200)
	h := object(t, v)
	id := h["id"].(string)
	v = call(t, srv.URL, "POST", list, req, owner, origin)
	expect(t, v, 200)
	if object(t, v)["id"] != id {
		t.Fatal("duplicate request")
	}
	action := func(op string, cookie *http.Cookie, want int) {
		t.Helper()
		r := call(t, srv.URL, "POST", base+"/host-preparations/"+id+"/"+op, map[string]any{"version": h["version"], "digest": h["digest"]}, cookie, origin)
		expect(t, r, want)
		if want == 200 {
			h = object(t, r)
		}
	}
	want := "succeeded"
	locks := 0
	if os.Getenv("NT_PDR_TEST_RESTART_RECEIPT") == "1" {
		flag, e := os.OpenFile("/run/reboot-required", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if e != nil {
			t.Fatal(e)
		}
		flag.Close()
		defer os.Remove("/run/reboot-required")
		want = "waiting_restart"
		locks = 1
	}
	action("approve", owner, 403)
	action("apply", owner, 403)
	action("approve", reviewer, 200)
	action("apply", owner, 200)
	if h["state"] != want {
		t.Fatalf("host prepare state %v", h["state"])
	}
	if want == "waiting_restart" {
		action("check", owner, 200)
		if h["state"] != "waiting_restart" {
			t.Fatal("cleared pending reboot without a new boot")
		}
	}
	if raw, e := exec.Command("/usr/bin/dpkg-query", "-W", "-f=${Version}", "nodejs").Output(); e != nil || string(raw) != "1.0+pdrtest" {
		t.Fatal("fixed package missing")
	}
	action("apply", owner, 409)
	var n int
	if e := pool.QueryRow(t.Context(), "SELECT count(*) FROM release_asset_reservations WHERE run_id=$1", id).Scan(&n); e != nil || n != locks {
		t.Fatal("incorrect asset reservation", n, e)
	}
}
