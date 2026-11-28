package application

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
)

// Start at the catalog entry selected when the UI opens. Native SCM is chosen
// explicitly. Both paths pin the reviewed template and compile the real durable
// Windows dispatch against an independently constructed V5/V7-style local scope.
func TestProjectWindowsLanguageTemplateToDispatch(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	agent := enrolledProbeAgent(t, srv, owner)
	cred := postID(t, srv, "/api/admin/credentials", credInput("windows-language-dispatch"), owner)
	cases := []struct {
		slug, language, hosting, entry, interpreter, account string
		extra                                                []string
		program                                              string
		args                                                 []string
	}{
		{"go-app", "go", "wrapper", "app.exe", "", "LocalService", []string{"--port", "18081"}, "app.exe", []string{"--port", "18081"}},
		{"node-app", "nodejs", "wrapper", "app/server.js", "runtime/node.exe", "NetworkService", []string{"--port", "18082"}, "runtime/node.exe", []string{"app/server.js", "--port", "18082"}},
		{"python-app", "python", "wrapper", "app.py", "runtime/python.exe", "LocalService", []string{"--port", "18083"}, "runtime/python.exe", []string{"app.py", "--port", "18083"}},
		{"native-app", "go", "native", "sample.exe", "", "LocalService", nil, "sample.exe", nil},
	}
	for _, tc := range cases {
		t.Run(tc.slug, func(t *testing.T) {
			ctx := t.Context()
			p := postID(t, srv, "/api/projects", map[string]any{"slug": tc.slug, "name": tc.slug}, owner)
			base := "/api/projects/" + p
			cin := componentInput()
			cin["runtime"] = tc.language
			c := postID(t, srv, base+"/components", cin, owner)
			env := postID(t, srv, base+"/environments", environmentInput(), owner)
			ui := unitInput(c, env)
			ui["mode"] = "windows-service"
			ui["targetOS"] = "windows"
			u := postID(t, srv, base+"/units", ui, owner)
			unit := base + "/units/" + u
			var actor string
			if e := pool.QueryRow(ctx, "SELECT owner_id FROM release_projects WHERE id=$1", p).Scan(&actor); e != nil {
				t.Fatal(e)
			}
			root := "C:\\NT-PDR SCM 验收 " + u + "-public"
			resp := call(t, srv.URL, "GET", unit+"/runtime-templates", nil, owner, origin)
			expect(t, resp, 200)
			var list projectrelease.RuntimeTemplates
			decodeTest(t, resp.body, &list)
			if !list.CanEdit || len(list.Items) < 2 || list.Items[0].Hosting != "wrapper" {
				t.Fatal("ordinary first selection", list)
			}
			chosen := list.Items[0]
			params := projectrelease.RuntimeTemplateInput{Directory: root, Entry: tc.entry, Account: tc.account, ServiceName: "pilot", Port: 18081, UnitVersion: list.UnitVersion, Arguments: tc.extra}
			wantArgs := tc.args
			if tc.hosting == "native" {
				for _, v := range list.Items {
					if v.Hosting == "native" {
						chosen = v
						break
					}
				}
				params.SCMWorkingDirectory = "C:\\Windows\\System32"
				wantArgs = []string{"--fixture", "nt-pdr-" + u + "-pilot", "18081", "api-ready"}
				params.Arguments = wantArgs
			}
			params.ID = chosen.ID
			params.Revision = chosen.Revision
			if tc.interpreter != "" {
				params.Interpreter = root + "\\" + strings.ReplaceAll(tc.interpreter, "/", "\\")
			}
			resp = call(t, srv.URL, "POST", unit+"/runtime-templates/preview", params, owner, origin)
			expect(t, resp, 200)
			var preview projectrelease.RuntimeTemplatePreview
			decodeTest(t, resp.body, &preview)
			resp = call(t, srv.URL, "POST", unit+"/runtime-templates/versions", projectrelease.TemplateVersionInput{Input: params, ReviewedSHA256: preview.SHA256}, owner, origin)
			expect(t, resp, 200)
			var pinned projectrelease.TemplateVersion
			decodeTest(t, resp.body, &pinned)
			config := preview.Config
			config.ReviewedTemplate = &pinned.TemplateVersionRef
			expect(t, call(t, srv.URL, "PUT", unit+"/runtime", projectrelease.RuntimeInput{Version: 1, Config: config}, owner, origin), 204)
			data := windowsLanguageTestArtifact(t, tc.program, tc.entry)
			sum := sha256.Sum256(data)
			digest := hex.EncodeToString(sum[:])
			up := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: c, Version: "1.0.0", TargetOS: "windows", TargetArch: "amd64", SHA256: digest}, data)
			expect(t, up, 200)
			artifact := object(t, up)["id"].(string)
			expect(t, call(t, srv.URL, "PUT", unit+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: artifact, SHA256: digest, Version: 2}, owner, origin), 204)
			asset := postID(t, srv, "/api/admin/assets", assetInput(tc.slug, cred, ""), owner)
			postID(t, srv, unit+"/targets", map[string]any{"version": 3, "assetId": asset}, owner)
			resp = call(t, srv.URL, "POST", base+"/versions", projectrelease.ReleaseVersionInput{Name: "v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: artifact, SHA256: digest}}}, owner, origin)
			expect(t, resp, 200)
			version := object(t, resp)
			resp = call(t, srv.URL, "POST", base+"/plans", projectrelease.ReleasePlanInput{Name: "template", UnitID: u, ReleaseVersionID: version["id"].(string), ManifestSHA256: version["manifestSha256"].(string), UnitVersion: 4, ComponentVersion: 1, EnvironmentVersion: 1}, owner, origin)
			expect(t, resp, 200)
			plan := object(t, resp)
			resp = call(t, srv.URL, "GET", base+"/plans/"+plan["id"].(string), nil, owner, origin)
			expect(t, resp, 200)
			var stored projectrelease.ReleasePlanDetail
			decodeTest(t, resp.body, &stored)
			got := stored.Snapshot.Runtime
			w := got.Deployment.WindowsService
			if got.ReviewedTemplate == nil || *got.ReviewedTemplate != pinned.TemplateVersionRef || w.Name != "pilot" || w.DisplayName != "Next Terminal pilot" || w.Account != tc.account || w.StartMode != "manual" || w.Hosting != tc.hosting || got.Process.StartTimeoutSeconds != 30 || got.Process.StopTimeoutSeconds != 10 || got.Process.Executable != root+"\\"+strings.ReplaceAll(tc.program, "/", "\\") {
				t.Fatal("reviewed runtime failed persisted comparison", got)
			}
			scope := projectwindowsjob.Scope{Owner: projectfilejob.Owner{ProjectID: p, UnitID: u, TargetID: asset, RunnerID: agent.AgentID}, Name: "pilot", PublicationRoot: root, Account: tc.account, Binding: projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: p, UnitID: u}, ReaderSID: "S-1-5-80-1-2-3-4-5"}}
			wantMax := uint32(16)
			if tc.hosting == "native" {
				scope.NativeExecutable = "sample.exe"
				scope.NativeWorkingDirectory = "C:\\Windows\\System32"
				wantMax = 1
			} else {
				scope.WrapperSHA256 = strings.Repeat("f", 64)
				scope.WrapperExecutable = root + "\\" + scope.Binding.Directory() + "\\nt-app-runner.exe"
			}
			target := projectrelease.WindowsPlanTarget{RunnerID: agent.AgentID, Platform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}, Scope: scope, ExecutionAllowed: true, RetentionSupported: true}
			if report := projectrelease.CheckWindowsPlan(stored, asset, &target); !report.Compatible {
				t.Fatal(report.Checks)
			}
			input := projectrelease.ServiceRunInput{AssetID: asset, SnapshotSHA256: stored.SnapshotSHA256, IdempotencyKey: uuid.NewString()}
			store := a.windowsRunStore(httptest.NewRequest("POST", "https://localhost/", nil))
			guard := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
			d, e := store.StartWindows(ctx, actor, p, stored.ID, input, target, guard, a.config.VaultKey)
			if e != nil {
				t.Fatal(e)
			}
			prog := d.Request.Program
			if e = d.Request.Validate(scope); e != nil || prog.Executable != tc.program || !slices.Equal(prog.Arguments, wantArgs) || prog.WorkingDirectory != "." || prog.MaxProcesses != wantMax || d.Request.Health.Path != "/health" || d.Request.Health.Port != params.Port || d.Request.Files.ArtifactSHA256 != digest {
				t.Fatal("registered scope and runner input disagree", prog, e)
			}
		})
	}
}

// Seed a reviewed revision produced before the SCM template catalog changed.
// The current picker must not issue that old default as a brand new review.
func TestProjectWindowsReviewedLegacyTemplateHistory(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, u, _, _, _, _, cfg := windowsPlanFixture(t, srv, owner, false)
	base := "/api/projects/" + p + "/units/" + u
	cfg.Process.Executable = cfg.Deployment.Directory + "\\current\\app.exe"
	cfg.Process.WorkingDirectory = cfg.Deployment.Directory + "\\current"
	cfg.Process.Arguments = []string{}
	cfg.Process.StartTimeoutSeconds = 60
	cfg.Process.StopTimeoutSeconds = 30
	cfg.Deployment.WindowsService = &projectrelease.WindowsServiceConfig{Name: "orders", DisplayName: "Orders", Account: "LocalService", StartMode: "automatic"}
	preview := projectrelease.RuntimeTemplatePreview{UnitVersion: 4, Template: projectrelease.RuntimeTemplate{ID: "windows-windows-service-go", Name: "windows / windows-service / go", Mode: "windows-service", Runtime: "go", TargetOS: "windows", Revision: 1, RequiresEntry: true}, Config: cfg}
	body, e := json.Marshal(struct {
		Project, Unit string
		Preview       projectrelease.RuntimeTemplatePreview
	}{p, u, preview})
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(body)
	preview.SHA256 = hex.EncodeToString(sum[:])
	body, e = json.Marshal(preview)
	if e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(t.Context(), "INSERT INTO release_template_versions(project_id,unit_id,revision,sha256,preview,actor_id) SELECT id,$2,1,$3,$4,owner_id FROM release_projects WHERE id=$1", p, u, preview.SHA256, body)
	if e != nil {
		t.Fatal(e)
	}
	cfg.ReviewedTemplate = &projectrelease.TemplateVersionRef{Revision: 1, SHA256: preview.SHA256}
	expect(t, call(t, srv.URL, "PUT", base+"/runtime", projectrelease.RuntimeInput{Version: 4, Config: cfg}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", base+"/runtime-templates/preview", projectrelease.RuntimeTemplateInput{ID: preview.Template.ID, Revision: 1, UnitVersion: 5, Directory: cfg.Deployment.Directory, Entry: "app.exe", Port: 8080}, owner, origin), 409)
}
