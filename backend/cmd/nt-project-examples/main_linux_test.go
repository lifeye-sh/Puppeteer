package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/migrations"
)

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
	err = pool.QueryRow(ctx, "UPDATE instance_state SET initialized_at=now(),vault_key_fingerprint=$1 RETURNING instance_id", identity.Digest(string(vault))).Scan(&instance)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, "INSERT INTO users(username,nickname,password_hash,type) VALUES($1,$1,'!','admin')", username)
	if err != nil {
		t.Fatal(err)
	}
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
}
