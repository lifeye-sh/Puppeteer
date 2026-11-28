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

func TestProjectUnitArtifactLifecycleAndIntegrity(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	ctx := context.Background()
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "unit artifact access", "permissions": []string{"project.manage"}}, owner)
	for _, name := range []string{"ua-edit", "ua-view", "ua-outside"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	editor, viewer, outside := loginAs(t, srv, "ua-edit"), loginAs(t, srv, "ua-view"), loginAs(t, srv, "ua-outside")
	p, u := targetFixture(t, srv, owner, "unit-artifact")
	base := "/api/projects/" + p
	path := base + "/units/" + u + "/artifact"
	addProjectMember(t, srv, owner, p, "ua-edit", "maintainer")
	addProjectMember(t, srv, owner, p, "ua-view", "viewer")
	cfg := configProject(t, srv.URL, owner, p)
	component := cfg["components"].([]any)[0].(map[string]any)
	c := component["id"].(string)
	environment := cfg["environments"].([]any)[0].(map[string]any)["id"].(string)
	data := projectZIP(t, "app")
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	input := projectrelease.ArtifactInput{ComponentID: c, Version: "v1", TargetOS: "linux", TargetArch: "amd64", SHA256: digest}
	upload := func(in projectrelease.ArtifactInput) string {
		t.Helper()
		r := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, in, data)
		expect(t, r, 200)
		return object(t, r)["id"].(string)
	}
	id := upload(input)
	input.Version = "v2"
	second := upload(input)
	input.TargetOS = "windows"
	wrongOS := upload(input)
	input.TargetOS = "linux"
	input.TargetArch = "arm64"
	wrongArch := upload(input)
	version := func() int64 {
		t.Helper()
		return int64(readTargets(t, srv, owner, path)["unit"].(map[string]any)["version"].(float64))
	}
	selection := func(id string) projectrelease.UnitArtifactInput {
		return projectrelease.UnitArtifactInput{ArtifactID: id, SHA256: digest, Version: version()}
	}
	state := readTargets(t, srv, owner, path)
	if state["artifact"] != nil {
		t.Fatal(state)
	}
	expect(t, call(t, srv.URL, "GET", path, nil, outside, origin), 404)
	expect(t, call(t, srv.URL, "PUT", path, selection(id), viewer, origin), 403)
	expect(t, call(t, srv.URL, "PUT", path, selection(id), outside, origin), 404)
	expect(t, call(t, srv.URL, "PUT", path, selection(wrongOS), owner, origin), 422)
	expect(t, call(t, srv.URL, "PUT", path, selection(wrongArch), owner, origin), 422)
	bad := selection(id)
	bad.SHA256 = strings.Repeat("0", 64)
	expect(t, call(t, srv.URL, "PUT", path, bad, owner, origin), 422)
	other := componentInput()
	other["slug"] = "other"
	otherID := postID(t, srv, base+"/components", other, owner)
	input.ComponentID = otherID
	input.TargetArch = "amd64"
	otherArtifact := upload(input)
	expect(t, call(t, srv.URL, "PUT", path, selection(otherArtifact), owner, origin), 422)
	p2, u2 := targetFixture(t, srv, owner, "unit-artifact-other")
	expect(t, call(t, srv.URL, "PUT", "/api/projects/"+p2+"/units/"+u2+"/artifact", selection(id), owner, origin), 404)
	expect(t, call(t, srv.URL, "GET", base+"/units/"+u2+"/artifact", nil, owner, origin), 404)
	saved := selection(id)
	expect(t, call(t, srv.URL, "PUT", path, saved, editor, origin), 204)
	expect(t, call(t, srv.URL, "PUT", path, saved, editor, origin), 409)
	state = readTargets(t, srv, viewer, path)
	if state["canEdit"] != false || state["artifact"].(map[string]any)["id"] != id || state["artifact"].(map[string]any)["referenceCount"] != float64(1) {
		t.Fatal(state)
	}
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+id, nil, owner, origin), 409)
	changed := unitInput(c, environment)
	changed["version"] = version()
	changed["targetArch"] = "arm64"
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u, changed, owner, origin), 409)
	comp := componentInput()
	comp["version"] = component["version"]
	comp["runtime"] = "python"
	expect(t, call(t, srv.URL, "PUT", base+"/components/"+c, comp, owner, origin), 409)
	// Database guards remain effective outside the application, including restore.
	if _, e := pool.Exec(ctx, `UPDATE release_units SET artifact_id=$2 WHERE id=$1`, u, wrongOS); e == nil {
		t.Fatal("database accepted incompatible artifact")
	}
	if _, e := pool.Exec(ctx, `UPDATE release_units SET target_arch='arm64' WHERE id=$1`, u); e == nil {
		t.Fatal("database accepted incompatible unit")
	}
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_unit_artifact_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.unit-artifact.%' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_unit_artifact_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_unit_artifact_audit();`); e != nil {
		t.Fatal(e)
	}
	before, projectBefore := version(), memberVersion(t, srv, owner, p)
	expect(t, call(t, srv.URL, "PUT", path, selection(second), owner, origin), 503)
	expect(t, call(t, srv.URL, "DELETE", fmt.Sprintf("%s?version=%d", path, before), nil, owner, origin), 503)
	if version() != before || memberVersion(t, srv, owner, p) != projectBefore || readTargets(t, srv, owner, path)["artifact"].(map[string]any)["id"] != id {
		t.Fatal("audit rollback failed")
	}
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_unit_artifact_audit ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	// Both replacement and clearing share optimistic concurrency with runtime/target edits.
	concurrent := selection(second)
	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- call(t, srv.URL, "PUT", path, concurrent, editor, origin).status }()
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for code := range codes {
		counts[code]++
	}
	if counts[204] != 1 || counts[409] != 1 {
		t.Fatal(counts)
	}
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+id, nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", fmt.Sprintf("%s?version=%d", path, version()-1), nil, owner, origin), 409)
	// Same-length corruption must not be admitted by merely checking ContentAvailable.
	if _, e := pool.Exec(ctx, `UPDATE release_artifact_chunks SET payload=set_byte(payload,0,get_byte(payload,0)#1) WHERE artifact_id=$1 AND chunk_index=0`, second); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "PUT", path, selection(second), owner, origin), 409)
	if _, e := pool.Exec(ctx, `DELETE FROM release_artifact_chunks WHERE artifact_id=$1`, second); e != nil {
		t.Fatal(e)
	}
	state = readTargets(t, srv, viewer, path)
	if state["artifact"].(map[string]any)["contentAvailable"] != false {
		t.Fatal(state)
	}
	expect(t, call(t, srv.URL, "PUT", path, selection(second), owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+second, nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", fmt.Sprintf("%s?version=%d", path, version()), nil, viewer, origin), 403)
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": true, "version": memberVersion(t, srv, owner, p)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "PUT", path, selection(second), owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", fmt.Sprintf("%s?version=%d", path, version()), nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": false, "version": memberVersion(t, srv, owner, p)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "DELETE", fmt.Sprintf("%s?version=%d", path, version()), nil, editor, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+second, nil, owner, origin), 204)
}

func TestProjectUnitArtifactDeleteSelectionRace(t *testing.T) {
	_, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, u := targetFixture(t, srv, owner, "artifact-race")
	base := "/api/projects/" + p
	path := base + "/units/" + u + "/artifact"
	cfg := configProject(t, srv.URL, owner, p)
	c := cfg["components"].([]any)[0].(map[string]any)["id"].(string)
	data := projectZIP(t, "app")
	hash := sha256.Sum256(data)
	digest := hex.EncodeToString(hash[:])
	in := projectrelease.ArtifactInput{ComponentID: c, Version: "race", TargetOS: "linux", TargetArch: "amd64", SHA256: digest}
	uploaded := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, in, data)
	expect(t, uploaded, 200)
	id := object(t, uploaded)["id"].(string)
	var selected, deleted result
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		selected = call(t, srv.URL, "PUT", path, projectrelease.UnitArtifactInput{ArtifactID: id, SHA256: digest, Version: 1}, owner, origin)
	}()
	go func() {
		defer wg.Done()
		deleted = call(t, srv.URL, "DELETE", base+"/artifacts/"+id, nil, owner, origin)
	}()
	wg.Wait()
	if !((selected.status == 204 && deleted.status == 409) || (selected.status == 404 && deleted.status == 204)) {
		t.Fatal("dangling reference race", selected, deleted)
	}
	if selected.status == 204 {
		expect(t, call(t, srv.URL, "DELETE", base+"/units/"+u+"?version=2", nil, owner, origin), 204)
		expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+id, nil, owner, origin), 204)
	}
}
