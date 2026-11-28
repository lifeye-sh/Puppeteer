package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectsource"
	"sync/atomic"
	"testing"
)

func TestProjectSourceImportPermissionsAuditAndIdempotency(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	project, _ := targetFixture(t, srv, owner, "source-import")
	cfg := configProject(t, srv.URL, owner, project)
	component := cfg["components"].([]any)[0].(map[string]any)["id"].(string)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, err := z.Create("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("source artifact")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	data := b.Bytes()
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	var hits atomic.Int32
	var revoke atomic.Bool
	var revoked atomic.Bool
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "reader" || p != "source-fixture-secret" {
			t.Error("invalid source credential")
			w.WriteHeader(401)
			return
		}
		hits.Add(1)
		switch r.URL.Path {
		case "/job/app/7/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 7, "building": false, "result": "SUCCESS", "artifacts": []map[string]string{{"relativePath": "app.zip"}}})
		case "/job/app/7/artifact/app.zip":
			if revoke.Load() {
				if _, e := pool.Exec(context.Background(), "UPDATE release_sources SET enabled=false,version=version+1 WHERE project_id=$1", project); e != nil {
					t.Error(e)
					w.WriteHeader(500)
					return
				}
				revoked.Store(true)
			}
			_, _ = w.Write(data)
		default:
			w.WriteHeader(404)
		}
	}))
	defer fixture.Close()
	a.config.ProjectJenkinsEndpoints = []string{fixture.URL}
	base := "/api/projects/" + project
	r := call(t, srv.URL, "POST", base+"/secrets", projectrelease.SecretInput{Name: "SOURCE_TOKEN", Value: "source-fixture-secret", Purpose: "external"}, owner, origin)
	expect(t, r, 200)
	secret := object(t, r)["id"].(string)
	if object(t, r)["purpose"] != "external" {
		t.Fatal("unexpected imported secret purpose")
	}
	input := projectrelease.SourceInput{Name: "fixed Jenkins", ComponentID: component, Kind: "jenkins", Endpoint: fixture.URL, Job: "app", Username: "reader", SecretID: secret, SecretVersion: 1}
	internal := generateTestSecret(t, srv, owner, base+"/secrets/generate", projectrelease.GenerateSecretInput{Name: "BUILD_INTERNAL", Purpose: "internal", IdempotencyKey: uuid.NewString()})
	wrongPurpose := input
	wrongPurpose.SecretID = internal.Secret.ID
	expect(t, call(t, srv.URL, "POST", base+"/sources", wrongPurpose, owner, origin), 422)
	r = call(t, srv.URL, "POST", base+"/sources", input, owner, origin)
	expect(t, r, 200)
	source := object(t, r)["id"].(string)
	refs := readTargets(t, srv, owner, base+"/secrets/"+secret+"/references")["items"].([]any)
	if len(refs) != 1 || refs[0].(map[string]any)["kind"] != "source" || refs[0].(map[string]any)["label"] != input.Name || refs[0].(map[string]any)["version"] != float64(1) {
		t.Fatal("missing source credential reference")
	}
	if bytes.Contains(r.body, []byte("source-fixture-secret")) {
		t.Fatal("credential exposed")
	}
	denied := input
	denied.Name = "unlisted"
	denied.Endpoint = "http://127.0.0.1:1"
	expect(t, call(t, srv.URL, "POST", base+"/sources", denied, owner, origin), 403)
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "source-viewer", "permissions": []string{"project.manage"}}, owner)
	postID(t, srv, "/api/admin/users", userInput("source-viewer", []string{role}, nil), owner)
	viewer := loginAs(t, srv, "source-viewer")
	addProjectMember(t, srv, owner, project, "source-viewer", "viewer")
	expect(t, call(t, srv.URL, "POST", base+"/sources", input, viewer, origin), 403)
	importInput := projectrelease.SourceImportInput{IdempotencyKey: uuid.NewString(), SourceVersion: 1, Version: "source-v1", TargetOS: "linux", TargetArch: "amd64", Selection: projectsource.Selection{Job: "app", RunID: 7, ArtifactPath: "app.zip", SHA256: sha}}
	path := base + "/sources/" + source + "/imports"
	expect(t, call(t, srv.URL, "POST", path, importInput, viewer, origin), 403)
	if hits.Load() != 0 {
		t.Fatal("denied source fetched")
	}
	bad := importInput
	bad.Selection.Job = "another-job"
	expect(t, call(t, srv.URL, "POST", path, bad, owner, origin), 422)
	if hits.Load() != 0 {
		t.Fatal("unbound job fetched")
	}
	ctx := context.Background()
	if _, err = pool.Exec(ctx, `CREATE FUNCTION reject_source_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.sources.imported' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_source_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_source_audit();`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", path, importInput, owner, origin), 503)
	var count int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM release_artifacts WHERE project_id=$1", project).Scan(&count); err != nil || count != 0 {
		t.Fatal("artifact audit rollback", count, err)
	}
	if _, err = pool.Exec(ctx, "DROP TRIGGER reject_source_audit ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	r = call(t, srv.URL, "POST", path, importInput, owner, origin)
	expect(t, r, 200)
	artifact := object(t, r)["id"].(string)
	before := hits.Load()
	r = call(t, srv.URL, "POST", path, importInput, owner, origin)
	expect(t, r, 200)
	if object(t, r)["id"] != artifact || hits.Load() != before {
		t.Fatal("idempotency lost")
	}
	changed := importInput
	changed.Version = "different"
	expect(t, call(t, srv.URL, "POST", path, changed, owner, origin), 409)
	r = call(t, srv.URL, "GET", base+"/artifacts/"+artifact+"/download", nil, owner, origin)
	expect(t, r, 200)
	if !bytes.Equal(data, r.body) {
		t.Fatal("source ZIP changed")
	}
	expect(t, call(t, srv.URL, "PUT", base+"/sources/"+source, map[string]any{"version": 1, "enabled": false}, owner, origin), 200)
	importInput.IdempotencyKey = uuid.NewString()
	importInput.Version = "source-v2"
	expect(t, call(t, srv.URL, "POST", path, importInput, owner, origin), 409)
	if hits.Load() != before {
		t.Fatal("disabled source fetched")
	}
	expect(t, call(t, srv.URL, "PUT", base+"/sources/"+source, map[string]any{"version": 2, "enabled": true}, owner, origin), 200)
	importInput.SourceVersion = 3
	revoke.Store(true)
	expect(t, call(t, srv.URL, "POST", path, importInput, owner, origin), 409)
	if !revoked.Load() {
		t.Fatal("revocation hook not reached")
	}
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM release_source_imports WHERE project_id=$1", project).Scan(&count); err != nil || count != 1 {
		t.Fatal("disabled during import committed", count, err)
	}
	r = call(t, srv.URL, "GET", path+"?page=1", nil, viewer, origin)
	expect(t, r, 200)
	if object(t, r)["total"] != float64(1) {
		t.Fatal("import history missing")
	}
	expect(t, call(t, srv.URL, "DELETE", base+"/artifacts/"+artifact, nil, owner, origin), 204)
	r = call(t, srv.URL, "GET", path+"?page=1", nil, viewer, origin)
	expect(t, r, 200)
	history := object(t, r)["items"].([]any)
	if len(history) != 1 || history[0].(map[string]any)["artifactId"] != nil {
		t.Fatal("deleted artifact provenance lost")
	}
}

func TestProjectSourceEndpointPolicy(t *testing.T) {
	for _, bad := range [][]string{
		{"https://user:password@example.com"},
		{"https://ci.example.test/?token=secret"},
		{"https://ci.example.test", "https://ci.example.test"},
		{""},
	} {
		if validateProjectSourceEndpoints(bad) == nil {
			t.Fatal("invalid endpoint policy accepted")
		}
	}
	if validateProjectSourceEndpoints([]string{"https://ci.example.test/jenkins", "http://127.0.0.1:8080"}) != nil {
		t.Fatal("explicit endpoint policy rejected")
	}
}
