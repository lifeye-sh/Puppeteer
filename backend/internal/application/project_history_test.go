//go:build linux

package application

import (
	"strings"
	"testing"
)

func TestProjectReleaseHistoryVisibilityAndLookup(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, app, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, app, srv, owner, "history-project")
	base := "/api/projects/" + f.Project
	history := base + "/release-history"
	empty := call(t, srv.URL, "GET", history, nil, owner, origin)
	expect(t, empty, 200)
	if len(object(t, empty)["items"].([]any)) != 0 {
		t.Fatal("a saved plan appeared as an execution")
	}
	id := postID(t, srv, base+"/plans/"+f.Plan+"/file-runs", f.Input, owner)
	lookup := "?kind=file&runId=" + id
	r := call(t, srv.URL, "GET", history+lookup, nil, owner, origin)
	expect(t, r, 200)
	record := object(t, r)["items"].([]any)[0].(map[string]any)
	if record["id"] != id || record["planId"] != f.Plan || record["unitId"] != f.Unit || record["state"] != "queued" || record["assetName"] == nil || record["environment"] == "" || record["version"] == "" {
		t.Fatalf("incorrect execution summary: %v", record)
	}
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "history reader", "permissions": []string{"project.manage"}}, owner)
	postID(t, srv, "/api/admin/users", userInput("history-viewer", []string{role}, nil), owner)
	viewer := loginAs(t, srv, "history-viewer")
	expect(t, call(t, srv.URL, "GET", history+lookup, nil, viewer, origin), 404)
	addProjectMember(t, srv, owner, f.Project, "history-viewer", "viewer")
	r = call(t, srv.URL, "GET", history+lookup, nil, viewer, origin)
	expect(t, r, 200)
	if strings.Contains(string(r.body), f.Asset) || strings.Contains(string(r.body), "assetName") || strings.Contains(string(r.body), "activity") || !strings.Contains(string(r.body), id) {
		t.Fatal("asset visibility was not applied to project history")
	}
	p, _ := targetFixture(t, srv, owner, "other-history")
	other := call(t, srv.URL, "GET", "/api/projects/"+p+"/release-history"+lookup, nil, owner, origin)
	expect(t, other, 200)
	if len(object(t, other)["items"].([]any)) != 0 {
		t.Fatal("returned another project's execution")
	}
	for _, query := range []string{"?size=0", "?page=-1", "?kind=invalid&runId="+id, "?runId=bad", "?kind=file"} {
		expect(t, call(t, srv.URL, "GET", history+query, nil, owner, origin), 422)
	}
}
