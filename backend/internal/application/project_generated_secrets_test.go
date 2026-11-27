package application

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/secretbox"
)

func generateTestSecret(t *testing.T, srv *httptest.Server, user *http.Cookie, path string, in projectrelease.GenerateSecretInput) projectrelease.GeneratedSecret {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.AddCookie(user)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("generation status=%d, cache control=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	var out projectrelease.GeneratedSecret
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProjectGeneratedSecrets(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	project := postID(t, srv, "/api/projects", map[string]any{"name": "生成测试", "slug": "generated"}, owner)
	base := "/api/projects/" + project
	path := base + "/secrets"
	first := projectrelease.GenerateSecretInput{Name: "INTERNAL", Purpose: "internal", IdempotencyKey: uuid.NewString()}
	internal := generateTestSecret(t, srv, owner, path+"/generate", first)
	if internal.Value != "" || internal.Replayed || internal.Secret.Purpose != "internal" || internal.Secret.Version != 1 {
		t.Fatal("unexpected internal generation metadata")
	}
	env := postID(t, srv, base+"/environments", environmentInput(), owner)
	variables := base + "/environments/" + env + "/variables"
	bind := func(id string, version int) any {
		return map[string]any{"version": version, "items": []any{map[string]any{"name": "KEY", "secretId": id, "secretVersion": 1}}}
	}
	expect(t, call(t, srv.URL, "PUT", variables, bind(internal.Secret.ID, 1), owner, origin), 204)
	rotation := projectrelease.GenerateSecretInput{Purpose: "internal", Version: 1, IdempotencyKey: uuid.NewString()}
	internalPath := path + "/" + internal.Secret.ID
	second := generateTestSecret(t, srv, owner, internalPath+"/generate", rotation)
	if second.Value != "" || second.Secret.Version != 2 || len(second.Secret.Versions) != 2 {
		t.Fatal("internal rotation failed")
	}
	replay := generateTestSecret(t, srv, owner, path+"/generate", first)
	if !replay.Replayed || replay.Secret.Version != 1 || replay.Value != "" {
		t.Fatal("late retry did not preserve original receipt")
	}
	refs := readTargets(t, srv, owner, internalPath+"/references")["items"].([]any)
	if len(refs) != 1 || refs[0].(map[string]any)["kind"] != "environment" || refs[0].(map[string]any)["version"] != float64(1) || !strings.HasSuffix(refs[0].(map[string]any)["label"].(string), " / KEY") {
		t.Fatal("environment reference was not pinned")
	}
	expect(t, call(t, srv.URL, "PUT", internalPath, map[string]any{"version": 2, "value": "manual"}, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", path+"/generate", map[string]any{"value": "manual", "name": "NO", "purpose": "internal", "idempotencyKey": uuid.NewString()}, owner, origin), 400)
	ctx := context.Background()
	open := func(id string, version int) string {
		t.Helper()
		var sealed []byte
		if err := pool.QueryRow(ctx, "SELECT sealed FROM release_project_secret_versions WHERE project_id=$1 AND secret_id=$2 AND version=$3", project, id, version).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		plain, err := secretbox.Open(bytes.Repeat([]byte{43}, 32), sealed, fmt.Sprintf("project-secret:%s:%s:%d", project, id, version))
		if err != nil {
			t.Fatal(err)
		}
		defer clear(plain)
		decoded, err := base64.RawURLEncoding.DecodeString(string(plain))
		if err != nil || len(decoded) != 32 || bytes.Contains(sealed, plain) {
			t.Fatal("invalid stored random secret")
		}
		clear(decoded)
		return string(plain)
	}
	if open(internal.Secret.ID, 1) == open(internal.Secret.ID, 2) {
		t.Fatal("rotation reused internal secret")
	}
	shared := projectrelease.GenerateSecretInput{Name: "SIGN", Purpose: "webhook", IdempotencyKey: uuid.NewString()}
	concurrent := make([]projectrelease.GeneratedSecret, 4)
	var wg sync.WaitGroup
	for i := range concurrent {
		wg.Add(1)
		go func() { defer wg.Done(); concurrent[i] = generateTestSecret(t, srv, owner, path+"/generate", shared) }()
	}
	wg.Wait()
	var disclosed, id string
	for _, v := range concurrent {
		if id == "" {
			id = v.Secret.ID
		}
		if v.Secret.ID != id || v.Secret.Version != 1 || v.Secret.Purpose != "webhook" || (v.Value != "" && (v.Replayed || disclosed != "")) || (v.Value == "" && !v.Replayed) {
			t.Fatal("ambiguous or repeated disclosure")
		}
		if !v.Replayed {
			disclosed = v.Value
		}
	}
	if disclosed == "" || open(id, 1) != disclosed {
		t.Fatal("shared signing value mismatch")
	}
	expect(t, call(t, srv.URL, "PUT", variables, bind(id, 2), owner, origin), 422)
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "Secret viewer", "permissions": []string{"project.manage"}}, owner)
	postID(t, srv, "/api/admin/users", userInput("secret-viewer", []string{role}, nil), owner)
	addProjectMember(t, srv, owner, project, "secret-viewer", "viewer")
	viewer := loginAs(t, srv, "secret-viewer")
	expect(t, call(t, srv.URL, "POST", path+"/generate", shared, viewer, origin), 403)
	expect(t, call(t, srv.URL, "GET", internalPath+"/references", nil, viewer, origin), 403)
	other := postID(t, srv, "/api/projects", map[string]any{"slug": "other-secrets", "name": "Other"}, owner)
	expect(t, call(t, srv.URL, "GET", "/api/projects/"+other+"/secrets/"+id+"/references", nil, owner, origin), 404)
	for _, cookie := range []*http.Cookie{owner, viewer} {
		list := call(t, srv.URL, "GET", path, nil, cookie, origin)
		expect(t, list, 200)
		metadata := object(t, list)
		if strings.Contains(string(list.body), disclosed) || metadata["supportsGeneration"] != true || metadata["canEdit"] != (cookie == owner) {
			t.Fatal("invalid secret list")
		}
	}
	var count int
	var audit string
	if err := pool.QueryRow(ctx, "SELECT count(*),coalesce(string_agg(details::text,''),'') FROM operation_logs WHERE action LIKE 'project.secrets.%'").Scan(&count, &audit); err != nil || count != 3 || strings.Contains(audit, disclosed) {
		t.Fatal("unexpected generation audit", err, count)
	}
	conflict := shared
	conflict.Name = "DIFFERENT"
	expect(t, call(t, srv.URL, "POST", path+"/generate", conflict, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", path+"/"+id+"?version=1", nil, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", path+"/generate", shared, owner, origin), 409)
	// An audit failure rolls back both the value and its receipt, so the same request can be retried.
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_generation() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.secrets.created' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_generation BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_generation()`); err != nil {
		t.Fatal(err)
	}
	shared.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", path+"/generate", shared, owner, origin), 503)
	if _, err := pool.Exec(ctx, "DROP TRIGGER reject_generation ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	retry := generateTestSecret(t, srv, owner, path+"/generate", shared)
	if retry.Replayed || retry.Value == "" || retry.Value == disclosed {
		t.Fatal("invalid retry after rollback")
	}
}
