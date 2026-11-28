//go:build linux

package application

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectrunner"
	"testing"
)

func TestProjectFileReconcileLostReceiptAndAudit(t *testing.T) {
	testFileReconcile(t, false)
}
func TestProjectFileConfirmActivatedJournalAndAudit(t *testing.T) {
	testFileReconcile(t, true)
}
func testFileReconcile(t *testing.T, interrupted bool) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02ServerWithPool(t, false, releaseClockSkewPool(t))
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "file-reconcile")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	path := base + "/plans/" + f.Plan + "/file-runs"
	r := call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	// Reject the control-plane success transaction after the Agent has durably
	// activated files. This reproduces a missing receipt without retrying writes.
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_file_success() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action IN ('project.files.succeeded','project.files.reconciled','project.files.activation_confirmed') THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_file_success BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_file_success();`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 503)
	check := func(state string, revision int64) {
		t.Helper()
		var actual string
		var rev int64
		if err := pool.QueryRow(ctx, "SELECT state FROM release_file_runs WHERE id=$1", id).Scan(&actual); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, "SELECT revision FROM release_file_instances WHERE unit_id=$1", f.Unit).Scan(&rev); err != nil {
			t.Fatal(err)
		}
		if actual != state || rev != revision {
			t.Fatal(actual, rev)
		}
	}
	check("unknown", 0)
	setReleaseDBClockOffset(t, pool, -2)
	reconcile := base + "/file-runs/" + id + "/reconcile"
	if interrupted {
		// Fault injection: restore the durable pre-final-save journal while
		// leaving the activated payload untouched. SIGKILL checkpoints are
		// covered separately by the projectfilejob subprocess tests.
		path := filepath.Join(f.Directory, "execution.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var journal struct {
			Version int `json:"version"`
			projectfilejob.View
		}
		if err = json.Unmarshal(raw, &journal); err != nil {
			t.Fatal(err)
		}
		record := &journal.Records[len(journal.Records)-1]
		record.State = projectrunner.Running
		record.Phase = "staged"
		record.Activation = nil
		record.FinishedAt = nil
		// Cleanup is recorded only in the final successful save. A staged
		// checkpoint cannot already claim that terminal retention completed.
		record.Retention = ""
		raw, err = json.Marshal(journal)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		expect(t, call(t, srv.URL, "POST", reconcile, map[string]any{}, owner, origin), 503)
		reconcile = base + "/file-runs/" + id + "/confirm-applied"
	}
	expect(t, call(t, srv.URL, "POST", reconcile, map[string]any{}, owner, origin), 503)
	check("unknown", 0)
	if _, err := pool.Exec(ctx, "DROP TRIGGER reject_file_success ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	// A project viewer with asset access may inspect history, but cannot reconcile.
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "file-observer", "permissions": []string{"project.manage"}}, owner)
	viewerID := postID(t, srv, "/api/admin/users", userInput("file-observer", []string{role}, nil), owner)
	viewer := loginAs(t, srv, "file-observer")
	addProjectMember(t, srv, owner, f.Project, "file-observer", "viewer")
	postID(t, srv, "/api/admin/grants", map[string]any{"userId": viewerID, "resourceId": f.Asset}, owner)
	expect(t, call(t, srv.URL, "POST", reconcile, map[string]any{}, viewer, origin), 403)
	check("unknown", 0)
	expect(t, call(t, srv.URL, "POST", reconcile, map[string]any{"receipt": "supplied-by-client"}, owner, origin), 400)
	// Membership changes invalidate the old plan's deploy context, but owner
	// operate permission still allows a read-only recovery of its actual result.
	expect(t, call(t, srv.URL, "POST", reconcile, map[string]any{}, owner, origin), 204)
	check("succeeded", 1)
	expect(t, call(t, srv.URL, "POST", reconcile, map[string]any{}, owner, origin), 204)
	r = call(t, srv.URL, "GET", base+"/file-runs/"+id, nil, owner, origin)
	expect(t, r, 200)
	view := object(t, r)
	if interrupted && (view["confirmedAt"] == nil || view["retention"] != "deferred") {
		t.Fatal("confirmation time or deferred retention missing", view)
	}
	events := view["events"].([]any)
	if len(events) != 4 || events[1].(map[string]any)["createdAt"] != view["startedAt"] || events[3].(map[string]any)["createdAt"] != view["endedAt"] {
		t.Fatal("file timeline used a different execution clock", events)
	}
	if view["canReconcile"] != false {
		t.Fatal(view)
	}
	var count int
	action := "project.files.reconciled"
	if interrupted {
		action = "project.files.activation_confirmed"
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM operation_logs WHERE action=$1", action).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	f.Input.IdempotencyKey = uuid.NewString()
	// Current configuration is unchanged by membership; new run can be queued.
	r = call(t, srv.URL, "POST", path, f.Input, owner, origin)
	expect(t, r, 200)
	next := object(t, r)["id"].(string)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+next+"/start", map[string]any{}, owner, origin), 204)
}
