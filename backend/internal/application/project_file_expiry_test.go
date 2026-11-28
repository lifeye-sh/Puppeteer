//go:build linux

package application

import (
	"context"
	"puppeteer/backend/internal/modules/projectrelease"
	"testing"
)

func TestProjectFileExpiryIsolatesAuditFailureAndLocks(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	first := fileRunFixture(t, a, srv, owner, "file-expiry-one")
	second := fileRunFixture(t, a, srv, owner, "file-expiry-two")
	create := func(f fileFixtureData) string {
		r := call(t, srv.URL, "POST", "/api/projects/"+f.Project+"/plans/"+f.Plan+"/file-runs", f.Input, owner, origin)
		expect(t, r, 200)
		return object(t, r)["id"].(string)
	}
	id1, id2 := create(first), create(second)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "UPDATE release_file_runs SET queue_until=now()-interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	// Transaction-local audit rejection for only the first project.
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_expiry_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.files.expired' AND NEW.actor_id IS NULL AND NEW.details->>'projectId'='`+first.Project+`' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_expiry_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_expiry_audit();`); err != nil {
		t.Fatal(err)
	}
	locked, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback(ctx)
	if _, err = locked.Exec(ctx, "SELECT id FROM release_file_runs WHERE id=$1 FOR UPDATE", id2); err != nil {
		t.Fatal(err)
	}
	store := a.projectFileStore("", "fixture")
	result, err := store.ExpirePage(ctx, projectrelease.FileExpiryCursor{})
	if err != nil || result.Examined != 2 || result.Failed != 1 || result.Skipped != 1 || result.Changed != 0 {
		t.Fatal(result, err)
	}
	if err = locked.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	result, err = store.ExpirePage(ctx, projectrelease.FileExpiryCursor{})
	if err != nil || result.Failed != 1 || result.Changed != 1 {
		t.Fatal(result, err)
	}
	var s1, s2 string
	if err = pool.QueryRow(ctx, "SELECT state FROM release_file_runs WHERE id=$1", id1).Scan(&s1); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, "SELECT state FROM release_file_runs WHERE id=$1", id2).Scan(&s2); err != nil {
		t.Fatal(err)
	}
	if s1 != "queued" || s2 != "cancelled" {
		t.Fatal(s1, s2)
	}
	if _, err = pool.Exec(ctx, "DROP TRIGGER reject_expiry_audit ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	if err = store.ExpireBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, "SELECT state FROM release_file_runs WHERE id=$1", id1).Scan(&s1); err != nil || s1 != "cancelled" {
		t.Fatal(s1, err)
	}
}
