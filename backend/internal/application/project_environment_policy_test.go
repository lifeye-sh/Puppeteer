package application

import (
	"fmt"
	"testing"
)

func TestProjectEnvironmentPolicy(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "env-policy", "permissions": []string{"project.manage"}}, owner)
	editorID := postID(t, srv, "/api/admin/users", userInput("env-editor", []string{role}, nil), owner)
	viewerID := postID(t, srv, "/api/admin/users", userInput("env-reviewer", []string{role}, nil), owner)
	editor := loginAs(t, srv, "env-editor")
	viewer := loginAs(t, srv, "env-reviewer")
	p, u := targetFixture(t, srv, owner, "environment-policy")
	base := "/api/projects/" + p
	addProjectMember(t, srv, owner, p, "env-editor", "maintainer")
	addProjectMember(t, srv, owner, p, "env-reviewer", "viewer")
	cfg := configProject(t, srv.URL, owner, p)
	env := cfg["environments"].([]any)[0].(map[string]any)
	unit := cfg["units"].([]any)[0].(map[string]any)
	component := cfg["components"].([]any)[0].(map[string]any)
	envBase := base + "/environments/" + env["id"].(string)
	path := envBase + "/access-policy"
	read := func(cookieName string) map[string]any {
		c := owner
		if cookieName == "editor" {
			c = editor
		}
		if cookieName == "viewer" {
			c = viewer
		}
		r := call(t, srv.URL, "GET", path, nil, c, origin)
		expect(t, r, 200)
		return object(t, r)
	}
	initial := read("editor")
	if initial["configure"] != true || initial["deploy"] != false || initial["approve"] != false {
		t.Fatal(initial)
	}
	empty := []string{}
	policy := map[string]any{"configure": empty, "deploy": []string{editorID}, "approve": []string{viewerID}, "operate": empty, "requireApproval": true}
	input := map[string]any{"version": env["version"], "policy": policy}
	expect(t, call(t, srv.URL, "PUT", path, input, editor, origin), 403)
	expect(t, call(t, srv.URL, "PUT", path, input, viewer, origin), 403)
	r := call(t, srv.URL, "PUT", path, input, owner, origin)
	expect(t, r, 200)
	updated := object(t, r)
	expect(t, call(t, srv.URL, "PUT", path, input, owner, origin), 409)
	for _, suffix := range []string{"/runtime", "/artifact", "/targets"} {
		r = call(t, srv.URL, "GET", base+"/units/"+u+suffix, nil, editor, origin)
		expect(t, r, 200)
		if object(t, r)["canEdit"] != false {
			t.Fatal("write advertised", suffix)
		}
	}
	if read("editor")["deploy"] != true || read("editor")["configure"] != false || read("viewer")["approve"] != true || read("viewer")["deploy"] != false {
		t.Fatal("action isolation")
	}
	expect(t, call(t, srv.URL, "PUT", envBase+"/variables", map[string]any{"version": updated["version"], "items": []any{}}, editor, origin), 403)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+u+"/runtime?version="+fmt.Sprint(unit["version"]), nil, editor, origin), 403)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+u+"/artifact?version="+fmt.Sprint(unit["version"]), nil, editor, origin), 403)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+u+"?version="+fmt.Sprint(unit["version"]), nil, editor, origin), 403)
	unitInput := map[string]any{"slug": unit["slug"], "name": "restricted", "description": "", "componentId": component["id"], "environmentId": env["id"], "targetOS": unit["targetOS"], "targetArch": unit["targetArch"], "mode": unit["mode"], "version": unit["version"]}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u, unitInput, editor, origin), 403)
	unitInput["slug"] = "another-unit"
	delete(unitInput, "version")
	expect(t, call(t, srv.URL, "POST", base+"/units", unitInput, editor, origin), 403)
	policy["configure"] = []string{viewerID}
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": updated["version"], "policy": policy}, owner, origin), 422)
	policy["configure"] = []string{editorID, editorID}
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": updated["version"], "policy": policy}, owner, origin), 422)
	policy["configure"] = []string{editorID}
	r = call(t, srv.URL, "PUT", path, map[string]any{"version": updated["version"], "policy": policy}, owner, origin)
	expect(t, r, 200)
	updated = object(t, r)
	expect(t, call(t, srv.URL, "PUT", envBase+"/variables", map[string]any{"version": updated["version"], "items": []any{}}, editor, origin), 204)
	expect(t, call(t, srv.URL, "PUT", base+"/members/"+editorID, map[string]any{"role": "viewer", "version": memberVersion(t, srv, owner, p)}, owner, origin), 200)
	if read("editor")["deploy"] != false || read("editor")["configure"] != false {
		t.Fatal("downgrade retained write")
	}
	expect(t, call(t, srv.URL, "DELETE", base+"/members/"+viewerID+"?version="+fmt.Sprint(memberVersion(t, srv, owner, p)), nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "GET", path, nil, viewer, origin), 404)
	// Owner can restore legacy configuration access without retaining a stale CAS.
	current := read("owner")
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": current["version"], "policy": nil}, owner, origin), 200)
	if read("owner")["policy"] != nil {
		t.Fatal("policy reset failed")
	}
}
