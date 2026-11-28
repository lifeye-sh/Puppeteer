package application

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"puppeteer/backend/internal/modules/backup"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/platform/secretbox"
	"strings"
	"sync"
	"testing"
)

func TestProjectVariablesPinnedSecretsAndRecovery(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p := postID(t, srv, "/api/projects", map[string]any{"slug": "secret-project", "name": "secret project"}, owner)
	base := "/api/projects/" + p
	env := postID(t, srv, base+"/environments", environmentInput(), owner)
	path := base + "/environments/" + env + "/variables"
	marker := "SECRET_VALUE_MUST_NOT_LEAK"
	secret := postID(t, srv, "/api/projects/"+strings.ToUpper(p)+"/secrets", map[string]any{"name": "DATABASE_PASSWORD", "value": marker}, owner)
	vars := []any{map[string]any{"name": "PORT", "value": "8080"}, map[string]any{"name": "PASSWORD", "secretId": secret, "secretVersion": 1}, map[string]any{"name": "EMPTY", "value": ""}}
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 1, "items": vars}, owner, origin), 204)
	expect(t, call(t, srv.URL, "PUT", base+"/secrets/"+secret, map[string]any{"version": 1, "value": "ROTATED_SECRET_VALUE"}, owner, origin), 200)
	expect(t, call(t, srv.URL, "PUT", base+"/secrets/"+secret, map[string]any{"version": 1, "value": "stale"}, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/secrets/"+secret+"?version=2", nil, owner, origin), 409)
	for _, url := range []string{path, base + "/secrets", base + "/configuration"} {
		r := call(t, srv.URL, "GET", url, nil, owner, origin)
		expect(t, r, 200)
		if strings.Contains(string(r.body), marker) || strings.Contains(string(r.body), "ROTATED_SECRET_VALUE") || strings.Contains(string(r.body), "sealed") {
			t.Fatal("secret leaked to response")
		}
	}
	state := readTargets(t, srv, owner, path)
	if state["version"] != float64(2) {
		t.Fatal(state)
	}
	// Legal maximum values must fit the route's bounded JSON decoder, even when escaped.
	largeSecret := postID(t, srv, base+"/secrets", map[string]any{"name": "LARGE", "value": strings.Repeat("<", 16384)}, owner)
	expect(t, call(t, srv.URL, "DELETE", base+"/secrets/"+largeSecret+"?version=1", nil, owner, origin), 204)
	for _, v := range state["items"].([]any) {
		row := v.(map[string]any)
		if row["name"] == "PASSWORD" && row["secretVersion"] != float64(1) {
			t.Fatal("rotation changed pinned reference")
		}
	}
	ctx := context.Background()
	var sealed []byte
	if err := pool.QueryRow(ctx, `SELECT sealed FROM release_project_secret_versions WHERE secret_id=$1 AND version=1`, secret).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(marker)) {
		t.Fatal("plaintext stored")
	}
	key := bytes.Repeat([]byte{43}, 32)
	plain, err := secretbox.Open(key, sealed, fmt.Sprintf("project-secret:%s:%s:1", p, secret))
	if err != nil || string(plain) != marker {
		t.Fatal("secret cannot decrypt", err)
	}
	clear(plain)
	var audit string
	if err = pool.QueryRow(ctx, `SELECT coalesce(string_agg(details::text,''),'') FROM operation_logs WHERE action LIKE 'project.%'`).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(audit, marker) || strings.Contains(audit, "ROTATED_SECRET_VALUE") || strings.Contains(audit, "DATABASE_PASSWORD") || strings.Contains(audit, "8080") {
		t.Fatal("audit contains configuration content")
	}
	mfa := bytes.Repeat([]byte{42}, 32)
	if _, err = pool.Exec(ctx, `UPDATE instance_state SET mfa_key_fingerprint=$1,vault_key_fingerprint=$2`, identity.Digest(string(mfa)), identity.Digest(string(key))); err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	bundle := backup.RecoveryBundle{Version: 1, MFAKey: hex.EncodeToString(mfa), VaultKey: hex.EncodeToString(key)}
	if err = bundle.Verify(ctx, conn.Conn()); err != nil {
		t.Fatal("recovery verification failed", err)
	}
	// Fingerprints can match while a row was sealed by an unrelated key. Verify all revisions.
	wrong, err := secretbox.Seal(bytes.Repeat([]byte{99}, 32), []byte(marker), fmt.Sprintf("project-secret:%s:%s:1", p, secret))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE release_project_secret_versions SET sealed=$2 WHERE secret_id=$1 AND version=1`, secret, wrong); err != nil {
		t.Fatal(err)
	}
	if err = bundle.Verify(ctx, conn.Conn()); err == nil || !strings.Contains(err.Error(), "project secret") {
		t.Fatal("wrong key in old revision accepted", err)
	}
	if _, err = pool.Exec(ctx, `UPDATE release_project_secret_versions SET sealed=$2 WHERE secret_id=$1 AND version=1`, secret, sealed); err != nil {
		t.Fatal(err)
	}
	vars[1] = map[string]any{"name": "PASSWORD", "secretId": secret, "secretVersion": 2}
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 2, "items": vars}, owner, origin), 204)
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 3, "items": []any{}}, owner, origin), 204)
	expect(t, call(t, srv.URL, "DELETE", base+"/secrets/"+secret+"?version=2", nil, owner, origin), 204)
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM release_project_secret_versions WHERE secret_id=$1`, secret).Scan(&count); err != nil || count != 0 {
		t.Fatal("deleted secret retained versions", err, count)
	}
	largeVariables := make([]any, 100)
	for i := range largeVariables {
		largeVariables[i] = map[string]any{"name": fmt.Sprintf("LARGE_%d", i), "value": strings.Repeat("<", 4096)}
	}
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 4, "items": largeVariables}, owner, origin), 204)
}

func TestProjectVariablesPermissionsValidationAndAtomicity(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "variables role", "permissions": []string{"project.manage"}}, admin)
	cookies := map[string]*http.Cookie{}
	for _, name := range []string{"variables-owner", "variables-editor", "variables-viewer", "variables-outsider"} {
		postID(t, srv, "/api/admin/users", userInput(name, []string{role}, nil), admin)
		cookies[name] = loginAs(t, srv, name)
	}
	owner, editor, viewer := cookies["variables-owner"], cookies["variables-editor"], cookies["variables-viewer"]
	p := postID(t, srv, "/api/projects", map[string]any{"slug": "variables", "name": "variables"}, owner)
	base := "/api/projects/" + p
	env := postID(t, srv, base+"/environments", environmentInput(), owner)
	path := base + "/environments/" + env + "/variables"
	addProjectMember(t, srv, owner, p, "variables-editor", "maintainer")
	addProjectMember(t, srv, owner, p, "variables-viewer", "viewer")
	secret := postID(t, srv, base+"/secrets", map[string]any{"name": "TOKEN", "value": "test-only-secret"}, owner)
	for _, cookie := range []*http.Cookie{editor, viewer} {
		expect(t, call(t, srv.URL, "GET", base+"/secrets", nil, cookie, origin), 200)
		expect(t, call(t, srv.URL, "POST", base+"/secrets", map[string]any{"name": "NEW", "value": "secret"}, cookie, origin), 403)
		expect(t, call(t, srv.URL, "PUT", base+"/secrets/"+secret, map[string]any{"value": "secret", "version": 1}, cookie, origin), 403)
		expect(t, call(t, srv.URL, "DELETE", base+"/secrets/"+secret+"?version=1", nil, cookie, origin), 403)
	}
	for _, cookie := range []*http.Cookie{cookies["variables-outsider"], admin} {
		expect(t, call(t, srv.URL, "GET", path, nil, cookie, origin), 404)
		expect(t, call(t, srv.URL, "GET", base+"/secrets", nil, cookie, origin), 404)
		expect(t, call(t, srv.URL, "POST", base+"/secrets", map[string]any{"name": "NEW", "value": "secret"}, cookie, origin), 404)
	}
	input := map[string]any{"version": 1, "items": []any{map[string]any{"name": "TOKEN", "secretId": secret, "secretVersion": 1}}}
	expect(t, call(t, srv.URL, "PUT", path, input, viewer, origin), 403)
	expect(t, call(t, srv.URL, "PUT", path, input, editor, origin), 204)
	expect(t, call(t, srv.URL, "PUT", path, input, editor, origin), 409)
	other := postID(t, srv, "/api/projects", map[string]any{"slug": "other", "name": "other"}, owner)
	foreign := postID(t, srv, "/api/projects/"+other+"/secrets", map[string]any{"name": "OTHER", "value": "other"}, owner)
	for _, items := range []any{
		nil,
		[]any{map[string]any{"name": "bad-name", "value": "x"}},
		[]any{map[string]any{"name": "lower", "value": "x"}},
		[]any{map[string]any{"name": "KEY", "value": "x"}, map[string]any{"name": "KEY", "value": "y"}},
		[]any{map[string]any{"name": "KEY", "value": "x", "secretId": secret, "secretVersion": 1}},
		[]any{map[string]any{"name": "KEY"}},
		[]any{map[string]any{"name": "KEY", "value": "a\x00b"}},
		[]any{map[string]any{"name": "KEY", "value": strings.Repeat("中", 1400)}},
		[]any{map[string]any{"name": "KEY", "secretId": foreign, "secretVersion": 1}},
		[]any{map[string]any{"name": "KEY", "secretId": secret, "secretVersion": 99}},
	} {
		expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 2, "items": items}, owner, origin), 422)
	}
	for _, value := range []string{"", strings.Repeat("x", 16385), "a\x00b"} {
		expect(t, call(t, srv.URL, "POST", base+"/secrets", map[string]any{"name": "INVALID", "value": value}, owner, origin), 422)
	}
	oversized := make([]any, 101)
	for i := range oversized {
		oversized[i] = map[string]any{"name": fmt.Sprintf("KEY_%d", i), "value": ""}
	}
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 2, "items": oversized}, owner, origin), 422)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_variable_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action LIKE 'project.variables.%' OR NEW.action LIKE 'project.secrets.%' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_variable_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_variable_audit();`); err != nil {
		t.Fatal(err)
	}
	before := memberVersion(t, srv, owner, p)
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 2, "items": []any{}}, owner, origin), 503)
	expect(t, call(t, srv.URL, "PUT", base+"/secrets/"+secret, map[string]any{"version": 1, "value": "rolled-back"}, owner, origin), 503)
	if memberVersion(t, srv, owner, p) != before {
		t.Fatal("parent revision did not roll back")
	}
	state := readTargets(t, srv, owner, path)
	if state["version"] != float64(2) || len(state["items"].([]any)) != 1 {
		t.Fatal("variables not rolled back")
	}
	var revisions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM release_project_secret_versions WHERE secret_id=$1`, secret).Scan(&revisions); err != nil || revisions != 1 {
		t.Fatal("secret rotation did not roll back", err)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER reject_variable_audit ON operation_logs`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses <- call(t, srv.URL, "PUT", path, map[string]any{"version": 2, "items": []any{map[string]any{"name": "PORT", "value": "3000"}}}, editor, origin).status
		}()
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for code := range statuses {
		counts[code]++
	}
	if counts[204] != 1 || counts[409] != 1 {
		t.Fatal("lost update", counts)
	}
	expect(t, call(t, srv.URL, "POST", base+"/archive", map[string]any{"version": memberVersion(t, srv, owner, p), "archived": true}, owner, origin), 200)
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"version": 3, "items": []any{}}, owner, origin), 409)
	expect(t, call(t, srv.URL, "DELETE", base+"/secrets/"+secret+"?version=1", nil, owner, origin), 409)
	if readTargets(t, srv, owner, path)["canEdit"] != false {
		t.Fatal("archived writable")
	}
}
