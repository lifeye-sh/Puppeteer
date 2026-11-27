package application

import (
	"context"
	"encoding/json"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectiis"
	"strings"
	"testing"
)

func systemdDeployment() *projectrelease.DeploymentConfig {
	return &projectrelease.DeploymentConfig{Directory: "/opt/apps/orders", RetainVersions: 3, Systemd: &projectrelease.SystemdConfig{Name: "orders", User: "orders", Restart: "on-failure", Enabled: true}}
}

func TestProjectDeploymentSnapshotAndPreflight(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "deployment-plan")
	base := "/api/projects/" + f.Project
	r := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, r, 200)
	old := object(t, r)
	oldPath := base + "/plans/" + old["id"].(string)
	oldHash := old["snapshotSha256"]
	r = call(t, srv.URL, "POST", oldPath+"/preflight", map[string]any{"snapshotSha256": oldHash}, owner, origin)
	expect(t, r, 200)
	if preflightCheck(t, object(t, r), "deployment-definition") != "blocked" {
		t.Fatal("missing definition passed")
	}
	cfg := processDefinition("linux")
	cfg.Deployment = systemdDeployment()
	path := base + "/units/" + f.Unit + "/runtime"
	in := projectrelease.RuntimeInput{Version: 4, Config: cfg}
	expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 204)
	expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 409)
	state := readTargets(t, srv, owner, path)
	if state["config"].(map[string]any)["deployment"].(map[string]any)["directory"] != cfg.Deployment.Directory {
		t.Fatal("definition not persisted")
	}
	got := readTargets(t, srv, owner, oldPath)
	if got["snapshotSha256"] != oldHash || got["configurationChanged"] != true {
		t.Fatal("legacy snapshot changed", got)
	}
	f.Input.UnitVersion = 5
	f.Input.Name = "with-deployment"
	r = call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, r, 200)
	plan := object(t, r)
	planPath := base + "/plans/" + plan["id"].(string)
	r = call(t, srv.URL, "POST", planPath+"/preflight", map[string]any{"snapshotSha256": plan["snapshotSha256"]}, owner, origin)
	expect(t, r, 200)
	if preflightCheck(t, object(t, r), "deployment-definition") != "passed" || object(t, r)["ready"] != false {
		t.Fatal("definition confused with deployment readiness")
	}
	cfg.Deployment.Systemd.Name = "changed"
	in.Version = 5
	expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 204)
	got = readTargets(t, srv, owner, planPath)
	frozen := got["snapshot"].(map[string]any)["runtime"].(map[string]any)["deployment"].(map[string]any)
	if frozen["systemd"].(map[string]any)["name"] != "orders" || got["snapshotSha256"] != plan["snapshotSha256"] || got["configurationChanged"] != true {
		t.Fatal("snapshot overwritten", got)
	}
	// The digest must also protect these newly added fields at rest.
	_, err := pool.Exec(context.Background(), `UPDATE release_plans SET snapshot=jsonb_set(snapshot,'{runtime,deployment,systemd,name}','"tampered"') WHERE id=$1`, plan["id"])
	if err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "GET", planPath, nil, owner, origin), 409)
}

func TestProjectDeploymentStrictInputAndRoles(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, u := targetFixture(t, srv, owner, "deployment-role")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "deployment view", "permissions": []string{"project.manage"}}, owner)
	postID(t, srv, "/api/admin/users", userInput("deployment-view", []string{role}, nil), owner)
	addProjectMember(t, srv, owner, p, "deployment-view", "viewer")
	viewer := loginAs(t, srv, "deployment-view")
	path := "/api/projects/" + p + "/units/" + u + "/runtime"
	cfg := processDefinition("linux")
	cfg.Deployment = systemdDeployment()
	in := projectrelease.RuntimeInput{Version: 1, Config: cfg}
	expect(t, call(t, srv.URL, "PUT", path, in, viewer, origin), 403)
	raw, _ := json.Marshal(in)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	d := body["config"].(map[string]any)["deployment"].(map[string]any)
	d["systemd"].(map[string]any)["command"] = "arbitrary"
	expect(t, call(t, srv.URL, "PUT", path, body, owner, origin), 400)
	cfg.Deployment.IIS = &projectrelease.IISConfig{}
	expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 422)
	cfg.Deployment.IIS = nil
	expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 204)
	if readTargets(t, srv, viewer, path)["config"].(map[string]any)["deployment"] == nil {
		t.Fatal("viewer cannot read definition")
	}
}

func TestProjectDeploymentWindowsDefinitions(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	for _, mode := range []string{"windows-service", "iis-static", "iis-aspnet", "iis-proxy"} {
		t.Run(mode, func(t *testing.T) {
			p := postID(t, srv, "/api/projects", map[string]any{"slug": mode, "name": mode}, owner)
			base := "/api/projects/" + p
			comp := componentInput()
			if mode == "iis-static" {
				comp["kind"] = "static"
				comp["runtime"] = "static"
			}
			if mode == "iis-aspnet" {
				comp["runtime"] = "dotnet"
			}
			c := postID(t, srv, base+"/components", comp, owner)
			e := postID(t, srv, base+"/environments", environmentInput(), owner)
			unit := unitInput(c, e)
			unit["targetOS"] = "windows"
			unit["mode"] = mode
			u := postID(t, srv, base+"/units", unit, owner)
			path := base + "/units/" + u + "/runtime"
			cfg := processDefinition("windows")
			version := int64(1)
			if mode == "iis-proxy" {
				expect(t, call(t, srv.URL, "PUT", path, projectrelease.RuntimeInput{Version: version, Config: cfg}, owner, origin), 204)
				legacy := readTargets(t, srv, owner, path)
				if legacy["processAllowed"] != true || legacy["config"].(map[string]any)["process"] == nil {
					t.Fatal("legacy proxy draft lost its editable process")
				}
				version++
			}
			cfg.Deployment = &projectrelease.DeploymentConfig{Directory: `D:\应用站点\orders`, RetainVersions: 3}
			if mode == "windows-service" {
				cfg.Deployment.WindowsService = &projectrelease.WindowsServiceConfig{Name: "orders", DisplayName: "订单服务", StartMode: "delayed-auto", Account: "LocalService"}
			} else {
				cfg.Process = nil
				cfg.Deployment.IIS = &projectrelease.IISConfig{SiteName: "orders", ApplicationPool: "orders-pool", ManagedRuntimeVersion: "none", PipelineMode: "Integrated", Bindings: []projectrelease.IISBinding{{Protocol: "https", IPAddress: "*", Port: 443, Hostname: "orders.example.com", CertificateThumbprint: strings.Repeat("A", 40), SNI: true}}}
				if mode == "iis-aspnet" {
					cfg.Deployment.IIS.ManagedRuntimeVersion = "v4.0"
				}
				if mode == "iis-proxy" {
					cfg.Deployment.IIS.UpstreamPort = 3000
				}
			}
			in := projectrelease.RuntimeInput{Version: version, Config: cfg}
			expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 204)
			got := readTargets(t, srv, owner, path)
			var roundTrip projectrelease.UnitRuntime
			raw, _ := json.Marshal(got)
			if err := json.Unmarshal(raw, &roundTrip); err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(cfg)
			actual, _ := json.Marshal(roundTrip.Config)
			if string(want) != string(actual) {
				t.Fatal("configuration not preserved", string(actual))
			}
			if cfg.Deployment.IIS != nil {
				if mode == "iis-proxy" {
					res := call(t, srv.URL, "GET", path+"/iis-proxy-package", nil, owner, origin)
					expect(t, res, 200)
					if err := projectiis.VerifyProxyPackage(3000, res.body); err != nil {
						t.Fatal(err)
					}
				}
				in.Version = version + 1
				cfg.Deployment.IIS.Bindings = append(cfg.Deployment.IIS.Bindings, cfg.Deployment.IIS.Bindings[0])
				expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 422)
				if readTargets(t, srv, owner, path)["unit"].(map[string]any)["version"] != float64(version+1) {
					t.Fatal("invalid binding changed version")
				}
			}
		})
	}
}

func TestProjectComposeDefinitionAPI(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p := postID(t, srv, "/api/projects", map[string]any{"slug": "compose-config", "name": "Compose"}, owner)
	base := "/api/projects/" + p
	c := postID(t, srv, base+"/components", componentInput(), owner)
	e := postID(t, srv, base+"/environments", environmentInput(), owner)
	unit := unitInput(c, e)
	unit["mode"] = "docker-compose"
	u := postID(t, srv, base+"/units", unit, owner)
	path := base + "/units/" + u + "/runtime"
	cfg := &projectrelease.RuntimeConfig{Health: projectrelease.HealthConfig{Kind: "none"}, Deployment: &projectrelease.DeploymentConfig{
		Directory: "/opt/apps/orders", RetainVersions: 3, Compose: &projectcompose.Config{Services: []projectcompose.Service{{Name: "web", Image: "docker.io/library/node@sha256:" + strings.Repeat("a", 64), UID: 1000, GID: 1000, MemoryMiB: 128, CPUPercent: 100, PIDs: 64, Restart: "on-failure", Command: []string{}, Ports: []projectcompose.Port{}}}},
	}}
	in := projectrelease.RuntimeInput{Version: 1, Config: cfg}
	expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 204)
	raw, _ := json.Marshal(in)
	var body map[string]any
	json.Unmarshal(raw, &body)
	body["version"] = 2
	services := body["config"].(map[string]any)["deployment"].(map[string]any)["compose"].(map[string]any)["services"].([]any)
	services[0].(map[string]any)["privileged"] = true
	expect(t, call(t, srv.URL, "PUT", path, body, owner, origin), 400)
	in.Version = 2
	cfg.Deployment.Compose.Services[0].Image = "node:latest"
	expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 422)
	cfg.Deployment.Compose.Services[0].Image = "docker.io/library/node@sha256:" + strings.Repeat("b", 64)
	expect(t, call(t, srv.URL, "PUT", path, in, owner, origin), 204)
	got := readTargets(t, srv, owner, path)
	services = got["config"].(map[string]any)["deployment"].(map[string]any)["compose"].(map[string]any)["services"].([]any)
	if services[0].(map[string]any)["image"] != cfg.Deployment.Compose.Services[0].Image {
		t.Fatal("Compose configuration not persisted")
	}
}
