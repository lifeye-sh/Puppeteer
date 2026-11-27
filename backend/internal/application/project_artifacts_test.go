package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"sync"
	"testing"
)

func projectZIP(t *testing.T, name string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, e := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if e != nil {
		t.Fatal(e)
	}
	f.Write(bytes.Repeat([]byte("payload"), 160000))
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func uploadProjectArtifact(t *testing.T, url, path string, cookie *http.Cookie, input projectrelease.ArtifactInput, data []byte) result {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	raw, _ := json.Marshal(input)
	w.WriteField("metadata", string(raw))
	part, e := w.CreateFormFile("file", "app.zip")
	if e != nil {
		t.Fatal(e)
	}
	part.Write(data)
	w.Close()
	req, e := http.NewRequest("POST", url+path, &b)
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Origin", origin)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return result{status: res.StatusCode, body: body}
}
func TestProjectArtifactsAuthorizationIntegrityAndAudit(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "artifact access", "permissions": []string{"project.manage"}}, owner)
	for _, name := range []string{"artifact-edit", "artifact-view", "artifact-outside"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), owner)
	}
	editor, viewer, outside := loginAs(t, srv, "artifact-edit"), loginAs(t, srv, "artifact-view"), loginAs(t, srv, "artifact-outside")
	p, _ := targetFixture(t, srv, owner, "artifact-test")
	base := "/api/projects/" + p
	path := base + "/artifacts"
	addProjectMember(t, srv, owner, p, "artifact-edit", "maintainer")
	addProjectMember(t, srv, owner, p, "artifact-view", "viewer")
	cfg := configProject(t, srv.URL, owner, p)
	component := cfg["components"].([]any)[0].(map[string]any)["id"].(string)
	data := projectZIP(t, "app/main.exe")
	hash := sha256.Sum256(data)
	in := projectrelease.ArtifactInput{ComponentID: component, Version: "1.0.0", TargetOS: "windows", TargetArch: "amd64", SHA256: hex.EncodeToString(hash[:])}
	expect(t, uploadProjectArtifact(t, srv.URL, path, nil, in, data), 401)
	expect(t, uploadProjectArtifact(t, srv.URL, path, viewer, in, data), 403)
	expect(t, uploadProjectArtifact(t, srv.URL, path, outside, in, data), 404)
	bad := in
	bad.SHA256 = strings.Repeat("0", 64)
	expect(t, uploadProjectArtifact(t, srv.URL, path, editor, bad, data), 422)
	expect(t, uploadProjectArtifact(t, srv.URL, path, editor, in, projectZIP(t, "../escape")), 422)
	p2, _ := targetFixture(t, srv, owner, "artifact-other")
	expect(t, uploadProjectArtifact(t, srv.URL, "/api/projects/"+p2+"/artifacts", owner, in, data), 404)
	uploaded := uploadProjectArtifact(t, srv.URL, path, editor, in, data)
	expect(t, uploaded, 200)
	id := object(t, uploaded)["id"].(string)
	expect(t, uploadProjectArtifact(t, srv.URL, path, owner, in, data), 409)
	state := readTargets(t, srv, viewer, path)
	if state["canEdit"] != false || len(state["items"].([]any)) != 1 {
		t.Fatal(state)
	}
	download := call(t, srv.URL, "GET", path+"/"+id+"/download", nil, viewer, origin)
	expect(t, download, 200)
	if !bytes.Equal(download.body, data) {
		t.Fatal("download changed")
	}
	expect(t, call(t, srv.URL, "GET", path+"/"+id+"/download", nil, outside, origin), 404)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, viewer, origin), 403)
	// Unregistered operations use the application's explicit unavailable fallback.
	expect(t, call(t, srv.URL, "PUT", path+"/"+id, nil, owner, origin), 501)
	ctx := context.Background()
	var count int
	if e := pool.QueryRow(ctx, `SELECT count(*) FROM release_artifact_chunks WHERE artifact_id=$1`, id).Scan(&count); e != nil || count != 2 {
		t.Fatal("chunk splitting", count, e)
	}
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_artifact_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.artifacts.%' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_artifact_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_artifact_audit();`); e != nil {
		t.Fatal(e)
	}
	before := memberVersion(t, srv, owner, p)
	in.Version = "audit-failure"
	expect(t, uploadProjectArtifact(t, srv.URL, path, owner, in, data), 503)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, owner, origin), 503)
	expect(t, call(t, srv.URL, "GET", path+"/"+id+"/download", nil, owner, origin), 503)
	if memberVersion(t, srv, owner, p) != before {
		t.Fatal("audit rollback failed")
	}
	if e := pool.QueryRow(ctx, `SELECT count(*) FROM release_artifacts`).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_artifact_audit ON operation_logs;`); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, `UPDATE release_artifact_chunks SET payload=set_byte(payload,0,get_byte(payload,0)#1) WHERE artifact_id=$1 AND chunk_index=0`, id); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "GET", path+"/"+id+"/download", nil, owner, origin), 409)
	if _, e := pool.Exec(ctx, `DELETE FROM release_artifact_chunks WHERE artifact_id=$1`, id); e != nil {
		t.Fatal(e)
	}
	state = readTargets(t, srv, owner, path)
	if state["items"].([]any)[0].(map[string]any)["contentAvailable"] != false {
		t.Fatal("missing content reported available")
	}
	expect(t, call(t, srv.URL, "GET", path+"/"+id+"/download", nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, editor, origin), 204)
	in.Version = "parallel"
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- uploadProjectArtifact(t, srv.URL, path, editor, in, data).status }()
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
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"archived": true, "version": memberVersion(t, srv, owner, p)}, owner, origin), 200)
	in.Version = "archived"
	expect(t, uploadProjectArtifact(t, srv.URL, path, owner, in, data), 409)
	state = readTargets(t, srv, viewer, path)
	id = state["items"].([]any)[0].(map[string]any)["id"].(string)
	expect(t, call(t, srv.URL, "GET", path+"/"+id+"/download", nil, viewer, origin), 200)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id, nil, owner, origin), 409)
}
func TestProjectArtifactQuotaAndComponentReference(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p := postID(t, srv, "/api/projects", map[string]any{"slug": "artifact-quota", "name": "quota", "description": ""}, owner)
	base := "/api/projects/" + p
	c := postID(t, srv, base+"/components", componentInput(), owner)
	data := projectZIP(t, "app")
	hash := sha256.Sum256(data)
	in := projectrelease.ArtifactInput{ComponentID: c, Version: "v1", TargetOS: "linux", TargetArch: "arm64", SHA256: hex.EncodeToString(hash[:])}
	uploaded := uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, in, data)
	expect(t, uploaded, 200)
	id := object(t, uploaded)["id"].(string)
	expect(t, call(t, srv.URL, "DELETE", base+"/components/"+c+"?version=1", nil, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+id, nil, owner, origin), 204)
	var count int
	if e := pool.QueryRow(context.Background(), `SELECT count(*) FROM release_artifact_chunks`).Scan(&count); e != nil || count != 0 {
		t.Fatal(count, e)
	}
	// Missing-content metadata still reserves space after control-plane recovery.
	for i := 0; i < 8; i++ {
		if _, e := pool.Exec(context.Background(), `INSERT INTO release_artifacts(project_id,component_id,version,target_os,target_arch,sha256,filename,size,expanded_size,entry_count) VALUES($1,$2,$3,'linux','amd64',$4,'fixture.zip',33554432,0,1)`, p, c, fmt.Sprint(i), in.SHA256); e != nil {
			t.Fatal(e)
		}
	}
	expect(t, uploadProjectArtifact(t, srv.URL, base+"/artifacts", owner, in, data), 409)
}
