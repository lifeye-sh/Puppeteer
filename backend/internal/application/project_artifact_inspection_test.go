package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"testing"
)

func nativeZIP(t *testing.T, machine uint16) []byte {
	t.Helper()
	header := make([]byte, 64)
	copy(header, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0})
	binary.LittleEndian.PutUint16(header[16:], 2)
	binary.LittleEndian.PutUint16(header[18:], machine)
	binary.LittleEndian.PutUint32(header[20:], 1)
	binary.LittleEndian.PutUint16(header[52:], 64)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, e := z.Create("bin/app")
	if e != nil {
		t.Fatal(e)
	}
	f.Write(header)
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestProjectArtifactInspectionRules(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	ctx := context.Background()
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "inspection access", "permissions": []string{"project.manage"}}, owner)
	for _, name := range []string{"inspect-edit", "inspect-view", "inspect-outside"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	editor, viewer, outside := loginAs(t, srv, "inspect-edit"), loginAs(t, srv, "inspect-view"), loginAs(t, srv, "inspect-outside")
	p, u := targetFixture(t, srv, owner, "artifact-inspection")
	base := "/api/projects/" + p
	path := base + "/artifacts"
	unitPath := base + "/units/" + u + "/artifact"
	addProjectMember(t, srv, owner, p, "inspect-edit", "maintainer")
	addProjectMember(t, srv, owner, p, "inspect-view", "viewer")
	cfg := configProject(t, srv.URL, owner, p)
	c := cfg["components"].([]any)[0].(map[string]any)["id"].(string)
	data := nativeZIP(t, 62)
	digest := sha256.Sum256(data)
	in := projectrelease.ArtifactInput{ComponentID: c, Version: "v1", TargetOS: "linux", TargetArch: "amd64", SHA256: hex.EncodeToString(digest[:])}
	result := uploadProjectArtifact(t, srv.URL, path, editor, in, data)
	expect(t, result, 200)
	a := object(t, result)
	if a["platformReport"].(map[string]any)["status"] != "headers-match" {
		t.Fatal(a)
	}
	in.Version = "wrong"
	in.TargetOS = "windows"
	result = uploadProjectArtifact(t, srv.URL, path, editor, in, data)
	expect(t, result, 422)
	if !strings.Contains(string(result.body), "artifact_platform_conflict") {
		t.Fatal(string(result.body))
	}
	arm := nativeZIP(t, 183)
	sum := sha256.Sum256(arm)
	in.SHA256 = hex.EncodeToString(sum[:])
	in.TargetOS = "linux"
	result = uploadProjectArtifact(t, srv.URL, path, editor, in, arm)
	expect(t, result, 422)
	in.Version = "legacy"
	in.TargetArch = "arm64"
	result = uploadProjectArtifact(t, srv.URL, path, editor, in, arm)
	expect(t, result, 200)
	id := object(t, result)["id"].(string)
	inspectPath := path + "/" + id + "/inspect"
	// Simulate pre-inspection metadata: the declaration was never checked and an
	// existing unit already references it. Reinspection must not silently unpin it.
	if _, e := pool.Exec(ctx, `UPDATE release_artifacts SET target_arch='amd64',platform_report=NULL WHERE id=$1;`, id); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, `UPDATE release_units SET artifact_id=$2 WHERE id=$1`, u, id); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", inspectPath, map[string]any{}, viewer, origin), 403)
	expect(t, call(t, srv.URL, "POST", inspectPath, map[string]any{"targetArch": "amd64"}, owner, origin), 400)
	expect(t, call(t, srv.URL, "POST", inspectPath, map[string]any{}, outside, origin), 404)
	expect(t, call(t, srv.URL, "POST", inspectPath, map[string]any{}, owner, "https://foreign.invalid"), 403)
	result = call(t, srv.URL, "POST", inspectPath, map[string]any{}, editor, origin)
	expect(t, result, 200)
	report := object(t, result)["platformReport"].(map[string]any)
	if report["status"] != "conflict" || report["conflictFiles"] != float64(1) {
		t.Fatal(report)
	}
	state := readTargets(t, srv, viewer, unitPath)
	if state["artifact"].(map[string]any)["id"] != id {
		t.Fatal("reinspection changed selection")
	}
	selection := projectrelease.UnitArtifactInput{ArtifactID: id, SHA256: in.SHA256, Version: 1}
	expect(t, call(t, srv.URL, "PUT", unitPath, selection, owner, origin), 422)
	// A stale or forged positive cached report never bypasses fresh content inspection.
	if _, e := pool.Exec(ctx, `UPDATE release_artifacts SET platform_report='{"version":1,"status":"headers-match"}' WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "PUT", unitPath, selection, owner, origin), 422)
	if _, e := pool.Exec(ctx, `UPDATE release_artifacts SET platform_report=NULL WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_inspection_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.artifacts.inspected' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_inspection_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_inspection_audit();`); e != nil {
		t.Fatal(e)
	}
	before := memberVersion(t, srv, owner, p)
	expect(t, call(t, srv.URL, "POST", inspectPath, map[string]any{}, owner, origin), 503)
	if memberVersion(t, srv, owner, p) != before {
		t.Fatal("project version not rolled back")
	}
	var empty bool
	if e := pool.QueryRow(ctx, `SELECT platform_report IS NULL FROM release_artifacts WHERE id=$1`, id).Scan(&empty); e != nil || !empty {
		t.Fatal("report not rolled back", e)
	}
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_inspection_audit ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "DELETE", unitPath+"?version=1", nil, editor, origin), 204)
	if _, e := pool.Exec(ctx, `UPDATE release_artifact_chunks SET payload=set_byte(payload,0,get_byte(payload,0)#1) WHERE artifact_id=$1`, id); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", inspectPath, map[string]any{}, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": true, "version": memberVersion(t, srv, owner, p)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "POST", fmt.Sprintf("%s/%s/inspect", path, a["id"]), map[string]any{}, owner, origin), 409)
}
