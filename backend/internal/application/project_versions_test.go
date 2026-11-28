package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"sync"
	"testing"
)

func TestProjectVersionsRules(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	ctx := context.Background()
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "versions access", "permissions": []string{"project.manage"}}, owner)
	for _, name := range []string{"version-edit", "version-view", "version-out"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	editor, viewer, outside := loginAs(t, srv, "version-edit"), loginAs(t, srv, "version-view"), loginAs(t, srv, "version-out")
	p, u := targetFixture(t, srv, owner, "version-test")
	base := "/api/projects/" + p
	path := base + "/versions"
	addProjectMember(t, srv, owner, p, "version-edit", "maintainer")
	addProjectMember(t, srv, owner, p, "version-view", "viewer")
	cfg := configProject(t, srv.URL, owner, p)
	component := cfg["components"].([]any)[0].(map[string]any)["id"].(string)
	second := postID(t, srv, base+"/components", map[string]any{"name": "前端", "slug": "frontend", "kind": "static", "runtime": "static", "description": ""}, owner)
	upload := func(c, name, os string) projectrelease.VersionArtifactInput {
		data := projectZIP(t, "app")
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])
		r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: c, Version: name, TargetOS: os, TargetArch: "amd64", SHA256: hash}, data)
		expect(t, r, 200)
		return projectrelease.VersionArtifactInput{ArtifactID: object(t, r)["id"].(string), SHA256: hash}
	}
	linux, windows, web, duplicate := upload(component, "v1", "linux"), upload(component, "v1", "windows"), upload(second, "v1", "linux"), upload(component, "v2", "linux")
	input := projectrelease.ReleaseVersionInput{Name: "1.0.0", Description: "测试组合", Items: []projectrelease.VersionArtifactInput{windows, web, linux}}
	expect(t, call(t, srv.URL, "POST", path, input, viewer, origin), 403)
	expect(t, call(t, srv.URL, "GET", path, nil, outside, origin), 404)
	expect(t, call(t, srv.URL, "POST", path, input, outside, origin), 404)
	expect(t, call(t, srv.URL, "POST", path, input, owner, "https://foreign.invalid"), 403)
	expect(t, call(t, srv.URL, "POST", path, map[string]any{"name": "bad", "items": input.Items, "mutable": true}, owner, origin), 400)
	r := call(t, srv.URL, "POST", path, input, editor, origin)
	expect(t, r, 200)
	v := object(t, r)
	id := v["id"].(string)
	if v["itemCount"] != float64(3) || len(v["manifestSha256"].(string)) != 64 {
		t.Fatal(v)
	}
	detail := call(t, srv.URL, "GET", path+"/"+id, nil, viewer, origin)
	expect(t, detail, 200)
	if object(t, detail)["canEdit"] != false {
		t.Fatal("viewer editable")
	}
	expect(t, call(t, srv.URL, "GET", path+"/"+id, nil, outside, origin), 404)
	input.Name = "1.0.0"
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	input.Name = "copy"
	input.Items = []projectrelease.VersionArtifactInput{linux, web, windows}
	r = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, r, 200)
	copyID := object(t, r)["id"].(string)
	if object(t, r)["manifestSha256"] != v["manifestSha256"] {
		t.Fatal("order or name changed digest")
	}
	input.Name = "COPY"
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	input.Name = "invalid"
	input.Items = []projectrelease.VersionArtifactInput{linux, duplicate}
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 422)
	input.Items = []projectrelease.VersionArtifactInput{linux, linux}
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 422)
	bad := linux
	bad.SHA256 = strings.Repeat("0", 64)
	input.Items = []projectrelease.VersionArtifactInput{bad}
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 422)
	other, _ := targetFixture(t, srv, owner, "version-other")
	input.Items = []projectrelease.VersionArtifactInput{linux}
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+other+"/versions", input, owner, origin), 404)
	expect(t, call(t, srv.URL, "GET", "/api/projects/"+other+"/versions/"+id, nil, owner, origin), 404)
	expect(t, call(t, srv.URL, "DELETE", "/api/projects/"+other+"/versions/"+id, nil, owner, origin), 404)
	// Composite FK pins project, component, platform and SHA even for other writers.
	for _, sql := range []string{`UPDATE release_artifacts SET sha256=repeat('0',64) WHERE id=$1`, `UPDATE release_artifacts SET target_arch='arm64' WHERE id=$1`, `DELETE FROM release_artifacts WHERE id=$1`} {
		if _, e := pool.Exec(ctx, sql, linux.ArtifactID); e == nil {
			t.Fatal("missing reference protection", sql)
		}
	}
	if _, e := pool.Exec(ctx, `UPDATE release_version_items SET project_id=$1 WHERE version_id=$2`, other, id); e == nil {
		t.Fatal("cross-project item allowed")
	}
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+linux.ArtifactID, nil, owner, origin), 409)
	// Unit and combination references are counted together; later uploads do not replace pins.
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/artifact", projectrelease.UnitArtifactInput{ArtifactID: linux.ArtifactID, SHA256: linux.SHA256, Version: 1}, owner, origin), 204)
	list := readTargets(t, srv, owner, base+"/artifacts")
	for _, item := range list["items"].([]any) {
		a := item.(map[string]any)
		if a["id"] == linux.ArtifactID && a["referenceCount"] != float64(3) {
			t.Fatal(a)
		}
	}
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_versions_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.versions.%' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_versions_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_versions_audit();`); e != nil {
		t.Fatal(e)
	}
	before := memberVersion(t, srv, owner, p)
	expect(t, call(t, srv.URL, "POST", path, projectrelease.ReleaseVersionInput{Name: "rollback", Items: []projectrelease.VersionArtifactInput{duplicate}}, owner, origin), 503)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, owner, origin), 503)
	if memberVersion(t, srv, owner, p) != before {
		t.Fatal("audit version not rolled back")
	}
	var count int
	if e := pool.QueryRow(ctx, `SELECT count(*) FROM release_versions WHERE project_id=$1`, p).Scan(&count); e != nil || count != 2 {
		t.Fatal(count, e)
	}
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_versions_audit ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	// A late failure rolls back all earlier report updates and creates no version.
	if _, e := pool.Exec(ctx, `UPDATE release_artifacts SET platform_report=NULL WHERE id=$1`, linux.ArtifactID); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, `UPDATE release_artifact_chunks SET payload=set_byte(payload,0,get_byte(payload,0)#1) WHERE artifact_id=$1`, windows.ArtifactID); e != nil {
		t.Fatal(e)
	}
	input.Items = []projectrelease.VersionArtifactInput{linux, windows}
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	var empty bool
	if e := pool.QueryRow(ctx, `SELECT platform_report IS NULL FROM release_artifacts WHERE id=$1`, linux.ArtifactID).Scan(&empty); e != nil || !empty {
		t.Fatal("partial report commit", e)
	}
	if _, e := pool.Exec(ctx, `DELETE FROM release_artifact_chunks WHERE artifact_id=$1`, windows.ArtifactID); e != nil {
		t.Fatal(e)
	}
	detail = call(t, srv.URL, "GET", path+"/"+id, nil, owner, origin)
	expect(t, detail, 200)
	if object(t, detail)["manifestSha256"] != v["manifestSha256"] {
		t.Fatal("missing bytes changed manifest")
	}
	missing := false
	for _, item := range object(t, detail)["artifacts"].([]any) {
		a := item.(map[string]any)
		if a["id"] == windows.ArtifactID {
			missing = a["contentAvailable"] == false
		}
	}
	if !missing {
		t.Fatal("missing bytes hidden")
	}
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, viewer, origin), 403)
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": true, "version": memberVersion(t, srv, owner, p)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "GET", path+"/"+id, nil, viewer, origin), 200)
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": false, "version": memberVersion(t, srv, owner, p)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, editor, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+windows.ArtifactID, nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+copyID, nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+windows.ArtifactID, nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+linux.ArtifactID, nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/units/"+u+"/artifact?version=2", nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+linux.ArtifactID, nil, owner, origin), 204)
}

func TestProjectVersionsInspectionAndRace(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	ctx := context.Background()
	p, _ := targetFixture(t, srv, owner, "versions-race")
	base := "/api/projects/" + p
	path := base + "/versions"
	c := configProject(t, srv.URL, owner, p)["components"].([]any)[0].(map[string]any)["id"].(string)
	data := nativeZIP(t, 183)
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, projectrelease.ArtifactInput{ComponentID: c, Version: "arm", TargetOS: "linux", TargetArch: "arm64", SHA256: hash}, data)
	expect(t, r, 200)
	aid := object(t, r)["id"].(string)
	input := projectrelease.ReleaseVersionInput{Name: "v1", Items: []projectrelease.VersionArtifactInput{{ArtifactID: aid, SHA256: hash}}}
	if _, e := pool.Exec(ctx, `UPDATE release_artifacts SET target_arch='amd64',platform_report='{"version":1,"status":"headers-match"}' WHERE id=$1`, aid); e != nil {
		t.Fatal(e)
	}
	r = call(t, srv.URL, "POST", path, input, owner, origin)
	expect(t, r, 422)
	if !strings.Contains(string(r.body), "artifact_platform_conflict") {
		t.Fatal(string(r.body))
	}
	if _, e := pool.Exec(ctx, `UPDATE release_artifacts SET target_arch='arm64' WHERE id=$1`, aid); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- call(t, srv.URL, "POST", path, input, owner, origin).status }()
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for code := range codes {
		counts[code]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatal(counts)
	}
	list := readTargets(t, srv, owner, path)
	id := list["items"].([]any)[0].(map[string]any)["id"].(string)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, owner, origin), 204)
	var created, deleted result
	wg.Add(2)
	go func() { defer wg.Done(); created = call(t, srv.URL, "POST", path, input, owner, origin) }()
	go func() {
		defer wg.Done()
		deleted = call(t, srv.URL, "DELETE", base+"/artifacts/"+aid, nil, owner, origin)
	}()
	wg.Wait()
	if !((created.status == 200 && deleted.status == 409) || (created.status == 404 && deleted.status == 204)) {
		t.Fatal("dangling version race", created, deleted)
	}
	// Quota is checked under the same project lock, before inspecting payloads.
	if _, e := pool.Exec(ctx, `INSERT INTO release_versions(project_id,name,manifest_sha256) SELECT $1,'quota-'||n,repeat('a',64) FROM generate_series(1,100) n`, p); e != nil {
		t.Fatal(e)
	}
	input.Name = fmt.Sprint("over-quota")
	expect(t, call(t, srv.URL, "POST", path, input, owner, origin), 409)
}
