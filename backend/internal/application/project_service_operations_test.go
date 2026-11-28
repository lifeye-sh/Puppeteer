//go:build linux

package application

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"os"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strings"
	"testing"
	"time"
)

func assertServiceOperationTransactions(t *testing.T, a *App, srv *httptest.Server, owner *http.Cookie, f serviceFixtureData, source string) {
	t.Helper()
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	path := base + "/service-runs/" + source + "/operations"
	store := a.projectServiceStore("", "fixture")
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	create := func() string {
		t.Helper()
		r := call(t, srv.URL, "POST", path, projectrelease.ServiceOperationInput{Action: "stop", IdempotencyKey: uuid.NewString()}, owner, origin)
		expect(t, r, 200)
		return object(t, r)["id"].(string)
	}
	id := create()
	// Restore runs inside one offline transaction. Roll back this isolated probe
	// so subsequent deployment tests retain their original asset.
	rollback := errors.New("rollback fixture")
	e := a.db.Within(ctx, func(c context.Context) error {
		if e := store.QuarantineRestore(c); e != nil {
			return e
		}
		var state, reason string
		var quarantine bool
		if e := a.db.Row(c, `SELECT o.state,o.reason,i.quarantined FROM release_service_operations o JOIN release_service_instances i USING(project_id,unit_id,asset_id) WHERE o.id=$1`, id).Scan(&state, &reason, &quarantine); e != nil {
			return e
		}
		if state != "cancelled" || reason != "restored_requires_review" || !quarantine {
			return errors.New("restore did not isolate queued operation")
		}
		return rollback
	})
	if !errors.Is(e, rollback) {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", base+"/service-operations/"+id+"/cancel", map[string]any{}, owner, origin), 204)
	id = create()
	if _, e = a.db.Exec(ctx, `UPDATE release_service_operations SET queue_until=now()-interval '1 second' WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	result, e := store.ExpireOperationPage(ctx, projectrelease.ServiceExpiryCursor{})
	if e != nil || result.Changed != 1 || result.Failed != 0 {
		t.Fatal(result, e)
	}
	op, _, e := store.GetOperation(ctx, f.Actor, f.Project, id, auth)
	if e != nil || op.Reason != "queue_expired" || op.State != projectrunner.Cancelled {
		t.Fatal(op.State, e)
	}
	in := projectrelease.ServiceOperationInput{Action: "stop", IdempotencyKey: uuid.NewString()}
	first := call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, first, 200)
	id = object(t, first)["id"].(string)
	duplicate := call(t, srv.URL, "POST", path, in, owner, origin)
	expect(t, duplicate, 200)
	if object(t, duplicate)["id"] != id {
		t.Fatal("operation duplicate")
	}
	in.Action = "restart"
	expect(t, call(t, srv.URL, "POST", path, in, owner, origin), 409)
	next := f.Input
	next.IdempotencyKey = uuid.NewString()
	expect(t, call(t, srv.URL, "POST", base+"/plans/"+f.Plan+"/service-runs", next, owner, origin), 409)
	target, e := a.connectivity.ResolveAgentService(ctx, f.Asset, f.Project, f.Unit)
	if e != nil {
		t.Fatal(e)
	}
	dispatch, e := store.BeginOperation(ctx, f.Actor, f.Project, id, serviceTarget(target), auth)
	if e != nil {
		t.Fatal(e)
	}
	if dispatch.Request.ExpectedRevision != 0 || dispatch.Request.Binding.LeaseEpoch != 2 {
		t.Fatal("operation counters")
	}
	denied := func(context.Context, string, string) error { return fault.Denied }
	if e = store.GuardOperation(ctx, f.Actor, f.Project, id, dispatch.ClaimToken, serviceTarget(target), denied); !errors.Is(e, fault.Denied) {
		t.Fatal("revoked access accepted", e)
	}
	q := dispatch.Request
	if q.Fresh(target.Scope, time.Now().UTC()) != nil || q.Fresh(target.Scope, q.Deadline) == nil || q.IssuedAt.Nanosecond()%1000 != 0 {
		t.Fatal("operation lease outside controller clock")
	}
	if _, e = a.db.Exec(ctx, "UPDATE release_test_clock_offset SET seconds=-2"); e != nil {
		t.Fatal(e)
	}
	digest, _ := q.Digest(target.Scope)
	now := time.Now().UTC()
	receipt := projectservicejob.OperationRecord{Request: q, RequestSHA256: digest, Revision: 1, State: projectrunner.Succeeded, StartedAt: q.IssuedAt, FinishedAt: &now, Steps: []projectservicejob.Step{{Name: "stop", State: "succeeded", StartedAt: q.IssuedAt, FinishedAt: &now}}, ActiveState: "inactive"}
	raw, _ := json.Marshal(receipt)
	expect(t, call(t, srv.URL, "POST", base+"/service-operations/"+id+"/complete", receipt, owner, origin), 501)
	if _, e = a.db.Exec(ctx, `CREATE FUNCTION reject_operation_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.service-operations.succeeded' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_operation_audit BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_operation_audit();`); e != nil {
		t.Fatal(e)
	}
	if e = store.CompleteOperation(ctx, f.Actor, f.Project, id, dispatch.ClaimToken, raw, auth); e == nil {
		t.Fatal("audit failure committed operation")
	}
	var state string
	var revision int
	var held bool
	if e = a.db.Row(ctx, `SELECT o.state,i.operation_revision,EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.run_id=o.id) FROM release_service_operations o JOIN release_service_instances i USING(project_id,unit_id,asset_id) WHERE o.id=$1`, id).Scan(&state, &revision, &held); e != nil || state != "running" || revision != 0 || !held {
		t.Fatal("partial operation commit", e)
	}
	if _, e = a.db.Exec(ctx, `DROP TRIGGER reject_operation_audit ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	if e = store.LostOperation(ctx, f.Project, id, dispatch.ClaimToken); e != nil {
		t.Fatal(e)
	}
	if e = store.ConfirmOperation(ctx, f.Actor, f.Project, id, raw, denied); !errors.Is(e, fault.Denied) {
		t.Fatal("revoked recovery", e)
	}
	if e = store.ConfirmOperation(ctx, f.Actor, f.Project, id, raw, auth); e != nil {
		t.Fatal(e)
	}
	if e = store.ConfirmOperation(ctx, f.Actor, f.Project, id, raw, auth); e != nil {
		t.Fatal("recovery idempotency", e)
	}
	history := call(t, srv.URL, "GET", path, nil, owner, origin)
	expect(t, history, 200)
	if object(t, history)["total"] != float64(3) {
		t.Fatal("operation history count", string(history.body))
	}
	for _, secret := range []string{"claimToken", "scopeSha256", "runnerId", f.Directory} {
		if strings.Contains(string(history.body), secret) {
			t.Fatal("private operation details exposed")
		}
	}
}

func assertNativeInterruptedOperation(t *testing.T, a *App, srv *httptest.Server, owner *http.Cookie, f serviceFixtureData, source string) {
	t.Helper()
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	response := call(t, srv.URL, "POST", base+"/service-runs/"+source+"/operations", projectrelease.ServiceOperationInput{Action: "restart", IdempotencyKey: uuid.NewString()}, owner, origin)
	expect(t, response, 200)
	id := object(t, response)["id"].(string)
	store := a.projectServiceStore("", "fixture")
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	target, e := a.connectivity.ResolveAgentService(ctx, f.Asset, f.Project, f.Unit)
	if e != nil {
		t.Fatal(e)
	}
	dispatch, e := store.BeginOperation(ctx, f.Actor, f.Project, id, serviceTarget(target), auth)
	if e != nil {
		t.Fatal(e)
	}
	q := dispatch.Request
	q.Deadline = time.Now().UTC().Add(3 * time.Second).Truncate(time.Microsecond)
	raw, _ := json.Marshal(q)
	digest, _ := q.Digest(target.Scope)
	if _, e = a.db.Exec(ctx, `UPDATE release_service_operations SET request=$2,request_sha256=$3,deadline=$4 WHERE id=$1`, id, raw, digest, q.Deadline); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(f.Agent.ServiceUnits[0].Root)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	journal, e := projectservicejob.Inspect(ctx, root, target.Scope)
	if e != nil {
		t.Fatal(e)
	}
	current := journal.Records[len(journal.Records)-1].Current
	guard := func(c context.Context) error {
		state, e := projectsystemd.Inspect(c, current.Definition)
		if e != nil {
			return e
		}
		if state.ActiveState != "active" {
			return projectrunner.ErrDenied
		}
		return nil
	}
	if _, e = projectservicejob.ExecuteOperation(ctx, root, target.Scope, q, guard); !errors.Is(e, projectservicejob.ErrUnknown) {
		t.Fatal("expected interruption after stop", e)
	}
	if e = store.LostOperation(ctx, f.Project, id, dispatch.ClaimToken); e != nil {
		t.Fatal(e)
	}
	path := base + "/service-operations/" + id + "/resolve-interrupted"
	expect(t, call(t, srv.URL, "POST", path, map[string]any{}, owner, origin), 409)
	time.Sleep(time.Until(q.Deadline) + 10*time.Millisecond)
	if _, e = a.db.Exec(ctx, `CREATE FUNCTION reject_interruption_resolution() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.service-operations.interruption_resolved' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_interruption_resolution BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_interruption_resolution();`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", path, map[string]any{}, owner, origin), 503)
	var state string
	var held bool
	if e = a.db.Row(ctx, `SELECT state,EXISTS(SELECT 1 FROM release_asset_reservations WHERE run_id=$1) FROM release_service_operations WHERE id=$1`, id).Scan(&state, &held); e != nil || state != "unknown" || !held {
		t.Fatal("resolution audit was not atomic", e)
	}
	if _, e = a.db.Exec(ctx, `DROP TRIGGER reject_interruption_resolution ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", path, map[string]any{}, owner, origin), 204)
	expect(t, call(t, srv.URL, "POST", path, map[string]any{}, owner, origin), 204)
	op, _, e := store.GetOperation(ctx, f.Actor, f.Project, id, auth)
	if e != nil || op.State != projectrunner.Failed || op.Reason != "interrupted_verified" || op.Receipt == nil || op.Receipt.ResolvedAt == nil {
		t.Fatal("resolution missing", e)
	}
	actual := call(t, srv.URL, "GET", base+"/service-runs/"+source+"/runtime", nil, owner, origin)
	expect(t, actual, 200)
	if object(t, actual)["activeState"] != "inactive" {
		t.Fatal("resolution restarted service")
	}
	next := call(t, srv.URL, "POST", base+"/service-runs/"+source+"/operations", projectrelease.ServiceOperationInput{Action: "start", IdempotencyKey: uuid.NewString()}, owner, origin)
	expect(t, next, 200)

	missingID := object(t, next)["id"].(string)
	missing, e := store.BeginOperation(ctx, f.Actor, f.Project, missingID, serviceTarget(target), auth)
	if e != nil {
		t.Fatal(e)
	}
	absent := missing.Request
	absent.Deadline = time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	raw, _ = json.Marshal(absent)
	digest, _ = absent.Digest(target.Scope)
	if _, e = a.db.Exec(ctx, `UPDATE release_service_operations SET request=$2,request_sha256=$3,deadline=$4 WHERE id=$1`, missingID, raw, digest, absent.Deadline); e != nil {
		t.Fatal(e)
	}
	if e = store.LostOperation(ctx, f.Project, missingID, missing.ClaimToken); e != nil {
		t.Fatal(e)
	}
	time.Sleep(time.Until(absent.Deadline) + 10*time.Millisecond)
	expect(t, call(t, srv.URL, "POST", base+"/service-operations/"+missingID+"/resolve-interrupted", map[string]any{}, owner, origin), 204)
	absentRun, _, e := store.GetOperation(ctx, f.Actor, f.Project, missingID, auth)
	if e != nil || absentRun.Receipt == nil || !absentRun.Receipt.NotStarted || !absentRun.Receipt.StartedAt.IsZero() || absentRun.Reason != "not_received_verified" {
		t.Fatal("absent dispatch resolution", e)
	}

}
