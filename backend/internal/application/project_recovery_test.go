//go:build linux

package application

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestProjectRecoveryChecksLostReceiptOnce(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "recovery-policy")
	base := "/api/projects/" + f.Project
	plan := base + "/plans/" + f.Plan
	policy := plan + "/recovery-policy"
	ctx := t.Context()
	expect(t, call(t, srv.URL, "PUT", policy, map[string]any{"enabled": true, "version": 0}, owner, origin), 200)
	expect(t, call(t, srv.URL, "PUT", policy, map[string]any{"enabled": false, "version": 0}, owner, origin), 409)
	r := call(t, srv.URL, "POST", plan+"/file-runs", f.Input, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	_, err := pool.Exec(ctx, `CREATE FUNCTION fail_recovery_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.files.succeeded' THEN RAISE EXCEPTION 'lost commit'; END IF; RETURN NEW; END $$; CREATE TRIGGER fail_recovery_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION fail_recovery_audit();`)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 503)
	v, err := a.claimRecovery(ctx, time.Now().Add(time.Hour))
	if err != nil || v.Run != id || v.Attempts != 1 {
		t.Fatal(v.Run, err)
	}
	if _, err = a.claimRecovery(ctx, time.Now()); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("duplicate claim", err)
	}
	if err = a.recoverInterrupted(ctx, v); err != nil {
		t.Fatal(err)
	}
	var state, outcome string
	var revision int
	err = pool.QueryRow(ctx, `SELECT r.state,k.outcome,i.revision FROM release_file_runs r JOIN release_recovery_checks k ON k.run_id=r.id JOIN release_file_instances i USING(project_id,unit_id,asset_id) WHERE r.id=$1`, id).Scan(&state, &outcome, &revision)
	if err != nil || state != "succeeded" || outcome != "receipt_confirmed" || revision != 1 {
		t.Fatal(state, outcome, revision, err)
	}
	if _, err = a.claimRecovery(ctx, time.Now().Add(time.Hour)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("terminal run scheduled", err)
	}
	r = call(t, srv.URL, "GET", policy, nil, owner, origin)
	expect(t, r, 200)
	if len(object(t, r)["checks"].([]any)) != 1 {
		t.Fatal("missing readback history")
	}
}

func TestProjectRecoveryStopsOnDrift(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "recovery-drift")
	ctx := t.Context()
	base := "/api/projects/" + f.Project
	path := base + "/plans/" + f.Plan
	expect(t, call(t, srv.URL, "PUT", path+"/recovery-policy", map[string]any{"enabled": true, "version": 0}, owner, origin), 200)
	r := call(t, srv.URL, "POST", path+"/file-runs", f.Input, owner, origin)
	expect(t, r, 200)
	id := object(t, r)["id"].(string)
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_success_ack() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.files.succeeded' THEN RAISE EXCEPTION 'lost ack'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_success_ack BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_success_ack()`); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/start", map[string]any{}, owner, origin), 503)
	if _, err := pool.Exec(ctx, `UPDATE release_units SET version=version+1 WHERE id=$1`, f.Unit); err != nil {
		t.Fatal(err)
	}
	v, err := a.claimRecovery(ctx, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.recoverInterrupted(ctx, v); err != nil {
		t.Fatal(err)
	}
	var outcome, state string
	var alerts int
	err = pool.QueryRow(ctx, `SELECT k.outcome,r.state,(SELECT count(*) FROM notification_events WHERE project_file_run_id=r.id AND event_type='project.release.attention') FROM release_file_runs r JOIN release_recovery_checks k ON k.run_id=r.id WHERE r.id=$1`, id).Scan(&outcome, &state, &alerts)
	if err != nil || outcome != "configuration_drift" || state != "unknown" || alerts != 1 {
		t.Fatal(outcome, state, alerts, err)
	}
	if _, err = a.claimRecovery(ctx, time.Now().Add(48*time.Hour)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("drifted run rescheduled", err)
	}
}
