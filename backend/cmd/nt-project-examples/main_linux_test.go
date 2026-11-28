package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"puppeteer/backend/internal/application"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/migrations"
)

type exampleClient struct {
	t      *testing.T
	server *httptest.Server
}

func (c exampleClient) request(method, path string, payload any, want int, out any) {
	c.t.Helper()
	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			c.t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, c.server.URL+path, &body)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Origin", "https://examples.test")
	req.Header.Set("Content-Type", "application/json")
	res, err := c.server.Client().Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		c.t.Fatalf("%s %s returned %d, want %d", method, path, res.StatusCode, want)
	}
	if out != nil {
		if err = json.NewDecoder(res.Body).Decode(out); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c exampleClient) verifyFileRun(project, plan, run string) {
	c.t.Helper()
	base := "/api/projects/" + project
	type runView struct{ ID, PlanID, State string }
	var list struct {
		Items []runView
		Total int
	}
	c.request("GET", base+"/plans/"+plan+"/file-runs", nil, 200, &list)
	want := runView{run, plan, "succeeded"}
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0] != want {
		c.t.Fatal("incorrect project file run history")
	}
	var detail struct {
		runView
		Events []struct{ FromState, ToState string }
	}
	c.request("GET", base+"/file-runs/"+run, nil, 200, &detail)
	if detail.runView != want || len(detail.Events) != 3 || detail.Events[2].ToState != "succeeded" {
		c.t.Fatal("incorrect file run detail or event timeline")
	}
}

func TestFreshTeachingInstance(t *testing.T) {
	raw := os.Getenv("NT_EXAMPLES_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("requires an empty dedicated examples database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, raw)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	defer pool.Close()
	var fresh bool
	err = pool.QueryRow(ctx, "SELECT current_database()='pdr_lab' AND current_user='pdr_lab' AND to_regclass('public.migration_history') IS NULL").Scan(&fresh)
	if err != nil || !fresh {
		t.Fatal("expected an empty disposable pdr_lab database")
	}
	if err = migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	vault := make([]byte, 32)
	if _, err = rand.Read(vault); err != nil {
		t.Fatal(err)
	}
	const username = "examples-test-owner"
	var instance string
	err = pool.QueryRow(ctx, "UPDATE instance_state SET vault_key_fingerprint=$1 RETURNING instance_id", identity.Digest(string(vault))).Scan(&instance)
	if err != nil {
		t.Fatal(err)
	}
	mfa := make([]byte, 32)
	if _, err = rand.Read(mfa); err != nil {
		t.Fatal(err)
	}
	app := application.New(pool, application.Config{EncryptionKey: mfa, VaultKey: vault, SecureCookies: true, AllowedOrigins: []string{"https://examples.test"}})
	server := httptest.NewTLSServer(app.Handler())
	defer server.Close()
	server.Client().Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := exampleClient{t, server}
	password := "Test!a2" + uuid.NewString()
	client.request("POST", "/api/setup-user", map[string]string{"username": username, "password": password, "newPassword2": password, "type": "admin", "recording": "enabled", "watermark": "enabled"}, 204, nil)
	client.request("POST", "/api/login", map[string]string{"username": username, "password": password}, 200, nil)
	for _, bad := range []struct {
		instance, owner string
		key             []byte
	}{
		{uuid.NewString(), username, vault}, {instance, "nonexistent", vault}, {instance, username, make([]byte, 32)},
	} {
		if _, err = seed(ctx, pool, bad.instance, bad.owner, bad.key); err == nil {
			t.Fatal("unexpected target accepted")
		}
	}
	first, err := seed(ctx, pool, instance, username, vault)
	if err != nil {
		t.Fatal(err)
	}
	second, err := seed(ctx, pool, instance, username, vault)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 4 || len(second) != 4 {
		t.Fatal("expected four projects")
	}
	for i, item := range first {
		if !item.Created || second[i].Created || item.ID != second[i].ID {
			t.Fatal("repeat created a new project", item.Slug)
		}
	}
	// Check the CLI configuration path too, including secret files and operator identity.
	for name, value := range map[string]string{"NT_DATABASE_URL": raw, "NT_VAULT_KEY": hex.EncodeToString(vault)} {
		path := filepath.Join(t.TempDir(), name)
		if err = os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(name, "")
		t.Setenv(name+"_FILE", path)
	}
	if err = run([]string{"-instance", instance, "-owner", username}); err != nil {
		t.Fatal(err)
	}
	var correct bool
	err = pool.QueryRow(ctx, `SELECT
       (SELECT count(*) FROM release_projects)=4 AND (SELECT count(*) FROM users)=2
       AND (SELECT count(*) FROM release_artifacts)=7 AND (SELECT count(*) FROM release_versions)=6
       AND (SELECT count(*) FROM release_project_secrets WHERE purpose='internal')=1
       AND (SELECT count(DISTINCT secret_version) FROM release_environment_variables)=2
       AND (SELECT count(*) FROM release_plan_reviews WHERE state='pending' AND expires_at>now())=1
       AND (SELECT count(*) FROM release_rollout_run_evidence WHERE installed)=2
       AND (SELECT count(*) FROM release_rollouts WHERE state='succeeded')=1
       AND (SELECT count(*) FROM release_file_events)=6
       AND (SELECT count(*) FROM agent_gateway_configs WHERE revoked_at IS NULL)=0
       AND NOT EXISTS (SELECT 1 FROM release_file_runs r JOIN release_units u ON u.id=r.unit_id
         JOIN release_environments e ON e.id=u.environment_id WHERE e.tier='production')
       AND (SELECT count(*) FROM release_units WHERE mode='iis-static')=1`).Scan(&correct)
	if err != nil || !correct {
		t.Fatalf("example content does not match the lessons: %v", err)
	}
	for _, slug := range []string{reviewSlug, staticSlug} {
		var project, plan, run string
		err = pool.QueryRow(ctx, `SELECT p.id,r.plan_id,r.id FROM release_projects p JOIN release_file_runs r ON r.project_id=p.id WHERE p.slug=$1`, slug).Scan(&project, &plan, &run)
		if err != nil {
			t.Fatal(err)
		}
		client.verifyFileRun(project, plan, run)
	}
}
