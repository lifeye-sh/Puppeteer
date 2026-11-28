package application

import (
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"testing"
)

func TestProjectRuntimeTemplatePreviewAndSave(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, u := targetFixture(t, srv, owner, "template-project")
	base := "/api/projects/" + p + "/units/" + u
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "template-view", "permissions": []string{"project.manage"}}, owner)
	postID(t, srv, "/api/admin/users", userInput("template-view", []string{role}, nil), owner)
	viewer := loginAs(t, srv, "template-view")
	addProjectMember(t, srv, owner, p, "template-view", "viewer")
	r := call(t, srv.URL, "GET", base+"/runtime-templates", nil, owner, origin)
	expect(t, r, 200)
	var list projectrelease.RuntimeTemplates
	decodeTest(t, r.body, &list)
	if len(list.Items) != 1 || !list.CanEdit {
		t.Fatal(list)
	}
	in := projectrelease.RuntimeTemplateInput{ID: list.Items[0].ID, Revision: 1, UnitVersion: list.UnitVersion, Directory: "/opt/orders", Entry: "app.js", User: "orders", Port: 8080}
	expect(t, call(t, srv.URL, "POST", base+"/runtime-templates/preview", in, viewer, origin), 403)
	r = call(t, srv.URL, "POST", base+"/runtime-templates/preview", in, owner, origin)
	expect(t, r, 200)
	var preview projectrelease.RuntimeTemplatePreview
	decodeTest(t, r.body, &preview)
	if len(preview.SHA256) != 64 {
		t.Fatal("missing template review digest")
	}
	pin := projectrelease.TemplateVersionInput{Input: in, ReviewedSHA256: strings.Repeat("0", 64)}
	versions := base + "/runtime-templates/versions"
	expect(t, call(t, srv.URL, "POST", versions, pin, owner, origin), 409)
	pin.ReviewedSHA256 = preview.SHA256
	expect(t, call(t, srv.URL, "POST", versions, pin, viewer, origin), 403)
	expect(t, call(t, srv.URL, "GET", versions, nil, viewer, origin), 403)
	for i := 0; i < 2; i++ {
		r = call(t, srv.URL, "POST", versions, pin, owner, origin)
		expect(t, r, 200)
		if object(t, r)["revision"] != float64(1) {
			t.Fatal("duplicate template version")
		}
	}
	r = call(t, srv.URL, "GET", versions, nil, owner, origin)
	expect(t, r, 200)
	var history []projectrelease.TemplateVersion
	decodeTest(t, r.body, &history)
	if len(history) != 1 || history[0].SHA256 != preview.SHA256 {
		t.Fatal("missing reviewed version")
	}
	preview.Config.ReviewedTemplate = &history[0].TemplateVersionRef
	original := preview.Config.Process.Executable
	preview.Config.Process.Executable = "/opt/substituted"
	expect(t, call(t, srv.URL, "PUT", base+"/runtime", projectrelease.RuntimeInput{Version: preview.UnitVersion, Config: preview.Config}, owner, origin), 409)
	preview.Config.Process.Executable = original
	before := readTargets(t, srv, owner, base+"/runtime")
	if before["config"] != nil || before["unit"].(map[string]any)["version"] != float64(list.UnitVersion) {
		t.Fatal("preview mutated runtime", before)
	}
	expect(t, call(t, srv.URL, "PUT", base+"/runtime", projectrelease.RuntimeInput{Version: preview.UnitVersion, Config: preview.Config}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", base+"/runtime-templates/preview", in, owner, origin), 409)
	after := readTargets(t, srv, owner, base+"/runtime")
	if after["config"] == nil {
		t.Fatal("template not saved")
	}
}
