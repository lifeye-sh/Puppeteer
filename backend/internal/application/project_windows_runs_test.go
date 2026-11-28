package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
)

func TestProjectWindowsRunsJournal(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, u, asset, _, _, plan, config := windowsPlanFixture(t, srv, owner, true)
	agent := enrolledProbeAgent(t, srv, owner)
	ctx := context.Background()
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, p).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	scope := projectwindowsjob.Scope{Owner: projectfilejob.Owner{ProjectID: p, UnitID: u, TargetID: asset, RunnerID: agent.AgentID}, Name: config.Deployment.WindowsService.Name, PublicationRoot: config.Deployment.Directory, WrapperSHA256: strings.Repeat("f", 64), Account: "LocalService"}
	scope.Binding = projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: p, UnitID: u}, ReaderSID: "S-1-5-80-1-2-3-4-5"}
	scope.WrapperExecutable = scope.PublicationRoot + `\` + scope.Binding.Directory() + `\nt-app-runner.exe`
	target := projectrelease.WindowsPlanTarget{RunnerID: agent.AgentID, Platform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}, Scope: scope, ExecutionAllowed: true, RetentionSupported: true}
	planID := plan["id"].(string)
	in := projectrelease.ServiceRunInput{AssetID: asset, SnapshotSHA256: plan["snapshotSha256"].(string), IdempotencyKey: uuid.NewString()}
	req := httptest.NewRequest("POST", "https://localhost/", nil)
	store := a.windowsRunStore(req)
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization("127.0.0.1"))
	endpoint := "/api/projects/" + p + "/plans/" + planID + "/windows-runs"
	expect(t, call(t, srv.URL, "POST", endpoint, in, nil, origin), 401)
	expect(t, call(t, srv.URL, "POST", endpoint, in, owner, origin), 409)
	d, e := store.StartWindows(ctx, actor, p, planID, in, target, auth, a.config.VaultKey)
	if e != nil || len(d.Artifact) == 0 {
		t.Fatal("start", e)
	}
	if len(d.Request.Program.Environment) != 1 || d.Request.Program.Environment[0] != "APP_PASSWORD=WINDOWS_PRIVATE_SECRET" {
		t.Fatal("pinned Windows variable unavailable")
	}
	var leaked bool
	if e = pool.QueryRow(ctx, `SELECT to_jsonb(r)::text LIKE '%WINDOWS_PRIVATE_SECRET%' FROM release_windows_runs r WHERE id=$1`, d.Run.ID).Scan(&leaked); e != nil || leaked {
		t.Fatal("secret in execution metadata", e)
	}
	dup, e := store.StartWindows(ctx, actor, p, planID, in, target, auth, a.config.VaultKey)
	if e != nil || dup.Run.ID != d.Run.ID || dup.Artifact != nil {
		t.Fatal("duplicate", e)
	}
	offlineRetry := call(t, srv.URL, "POST", endpoint, in, owner, origin)
	expect(t, offlineRetry, 200)
	if object(t, offlineRetry)["id"] != d.Run.ID {
		t.Fatal("replay did not return durable ID")
	}
	next := in
	next.IdempotencyKey = uuid.NewString()
	if _, e = store.StartWindows(ctx, actor, p, planID, next, target, auth, a.config.VaultKey); !errors.Is(e, fault.Conflict) {
		t.Fatal("concurrent run", e)
	}
	history := call(t, srv.URL, "GET", endpoint, nil, owner, origin)
	expect(t, history, 200)
	for _, detail := range []string{"PRIVATE_WINDOWS_ARGUMENT", "WINDOWS_PRIVATE_SECRET", scope.WrapperExecutable, scope.WrapperSHA256, scope.Binding.ReaderSID} {
		if strings.Contains(string(history.body), detail) {
			t.Fatal("history projection contained private data")
		}
	}
	if !strings.Contains(string(history.body), d.Run.ID) {
		t.Fatal("missing history")
	}
	pexec := projectwindowsjob.PreparedExecution{Preparation: d.Request.Query(), ConfigSHA256: strings.Repeat("a", 64), ManifestSHA256: strings.Repeat("b", 64)}
	with := func(fn func(context.Context, projectrelease.WindowsRun) error) error {
		return store.WithWindowsRun(ctx, actor, p, d.Run.ID, false, auth, fn)
	}
	if e = with(func(c context.Context, r projectrelease.WindowsRun) error {
		return store.MarkWindowsPrepared(c, r, pexec)
	}); e != nil {
		t.Fatal("prepare", e)
	}
	f := d.Request.Files
	dig, _ := scope.Digest()
	m := projectwindowsjob.ExecutionMessage{Type: projectwindowsjob.ExecutionStream, QueryID: uuid.NewString(), ScopeSHA256: dig, ConnectionEpoch: 1, Request: pexec, IssuedAt: f.IssuedAt, Deadline: f.Deadline}
	raw, _ := json.Marshal(pexec)
	sum := sha256.Sum256(raw)
	now := time.Now().UTC()
	ver := &projectwindowsjob.ExecutionVersion{AttemptID: f.Binding.RequestID, ArtifactSHA256: f.ArtifactSHA256, ConfigSHA256: pexec.ConfigSHA256, ManifestSHA256: pexec.ManifestSHA256}
	receipt := projectwindowsjob.ExecutionReceipt{Type: m.Type, QueryID: m.QueryID, ConnectionEpoch: m.ConnectionEpoch, ScopeSHA256: dig, RequestSHA256: hex.EncodeToString(sum[:]), Binding: f.Binding, Revision: 1, State: projectrunner.Succeeded, Reason: "healthy", Steps: []projectwindowsjob.Step{{Name: "install_candidate", State: "succeeded"}, {Name: "verify_identity", State: "succeeded"}, {Name: "start_candidate", State: "succeeded"}, {Name: "health_candidate", State: "succeeded"}}, Installed: ver, Current: ver, StartedAt: f.IssuedAt, FinishedAt: &now, ObservedAt: now}
	raw, _ = json.Marshal(receipt)
	if e = with(func(c context.Context, r projectrelease.WindowsRun) error {
		return store.FinishWindows(c, actor, r, m, raw)
	}); e != nil {
		t.Fatal("finish", e)
	}
	opInput := projectrelease.ServiceOperationInput{Action: "stop", IdempotencyKey: uuid.NewString()}
	online := func(context.Context, projectrelease.WindowsRun) error { return nil }
	op, createdOp, e := store.BeginWindowsOperation(ctx, actor, p, d.Run.ID, opInput, auth, online)
	if e != nil || !createdOp || op.LeaseEpoch != 2 {
		t.Fatal("admit Windows operation", op, e)
	}
	duplicate, again, e := store.BeginWindowsOperation(ctx, actor, p, d.Run.ID, opInput, auth, online)
	if e != nil || again || duplicate.ID != op.ID {
		t.Fatal("idempotent operation", duplicate, e)
	}
	if _, e = store.StartWindows(ctx, actor, p, planID, next, target, auth, a.config.VaultKey); !errors.Is(e, fault.Conflict) {
		t.Fatal("operation reservation bypassed", e)
	}
	opMessage := m
	opMessage.Type = projectwindowsjob.OperationStream
	opMessage.QueryID = uuid.NewString()
	opMessage.Operation = &op.Operation
	opMessage.IssuedAt = op.IssuedAt
	opMessage.Deadline = op.Deadline
	opReceipt := receipt
	opReceipt.Type = opMessage.Type
	opReceipt.QueryID = opMessage.QueryID
	opReceipt.ObservedAt = time.Now().UTC()
	opReceipt.Operation = &projectwindowsjob.OperationResult{Operation: op.Operation, SourceID: d.Run.ID, State: "succeeded", Observation: &projectwindowsjob.RuntimeObservation{State: "stopped", Health: "not_running", Integrity: "verified", CheckedAt: opReceipt.ObservedAt}}
	opRaw, _ := json.Marshal(opReceipt)
	if e = store.WithWindowsOperation(ctx, actor, p, op.ID, false, auth, func(c context.Context, r projectrelease.WindowsRun, o projectrelease.WindowsOperation) error {
		return store.FinishWindowsOperation(c, actor, r, o, opMessage, opRaw)
	}); e != nil {
		t.Fatal("finish operation", e)
	}
	opList := call(t, srv.URL, "GET", "/api/projects/"+p+"/windows-runs/"+d.Run.ID+"/operations", nil, owner, origin)
	expect(t, opList, 200)
	if !strings.Contains(string(opList.body), op.ID) {
		t.Fatal("missing operation history")
	}
	d, e = store.StartWindows(ctx, actor, p, planID, next, target, auth, a.config.VaultKey)
	if e != nil || d.Request.Files.ExpectedRevision != 1 || d.Request.Files.Binding.LeaseEpoch != 3 {
		t.Fatal("upgrade", e)
	}
	expect(t, call(t, srv.URL, "POST", "/api/projects/"+p+"/windows-runs/"+d.Run.ID+"/cancel", map[string]any{}, owner, origin), 204)
	if e = with(func(context.Context, projectrelease.WindowsRun) error { return nil }); !errors.Is(e, fault.Conflict) {
		t.Fatal("cancel did not revoke execution", e)
	}
	var count int
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM release_asset_reservations WHERE run_id=$1 AND kind='windows-service'`, d.Run.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal("missing unknown reservation", e)
	}
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM notification_events WHERE project_windows_run_id IS NOT NULL AND event_type IN ('project.release.succeeded','project.release.unknown')`).Scan(&count); e != nil || count != 2 {
		t.Fatal("missing Windows release notifications", e, count)
	}
	// Model a restarted controller with an expired file lease. The remote
	// tombstone must bind that exact request before the reservation disappears.
	original := d.Run.Preparation
	original.Files.IssuedAt = original.Files.IssuedAt.Add(-time.Hour)
	original.Files.Deadline = original.Files.Deadline.Add(-time.Hour)
	body, _ := json.Marshal(original)
	if _, e = pool.Exec(ctx, `UPDATE release_windows_runs SET preparation=$2,started_at=$3,deadline=$4 WHERE id=$1`, d.Run.ID, body, original.Files.IssuedAt, original.Files.Deadline); e != nil {
		t.Fatal(e)
	}
	issued := time.Now().UTC()
	at := issued.Add(time.Millisecond)
	control := projectwindowsjob.PreparationControl{Type: projectwindowsjob.PreparationAbandonStream, QueryID: uuid.NewString(), ScopeSHA256: dig, ConnectionEpoch: 2, IssuedAt: issued, Deadline: issued.Add(15 * time.Second), Query: original}
	proof := projectwindowsjob.PreparationControlReceipt{Type: control.Type, QueryID: control.QueryID, ScopeSHA256: dig, ConnectionEpoch: 2, ObservedAt: at, Status: projectwindowsjob.PreparationStatus{RequestID: original.Files.Binding.RequestID, RequestSHA256: original.RequestSHA256, State: "abandoned", Phase: "not_received", AbandonedAt: &at}}
	body, _ = json.Marshal(proof)
	e = store.WithWindowsRun(ctx, actor, p, d.Run.ID, true, auth, func(c context.Context, r projectrelease.WindowsRun) error {
		return store.AbandonWindows(c, actor, r, control, body)
	})
	if e != nil {
		t.Fatal("recovery", e)
	}
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM release_asset_reservations WHERE run_id=$1`, d.Run.ID).Scan(&count); e != nil || count != 0 {
		t.Fatal("recovery left reservation", e, count)
	}
	base := "/api/projects/" + p
	rollbackPath := base + "/windows-runs/" + receipt.Binding.RunID + "/rollback-plan"
	expect(t, call(t, srv.URL, "GET", rollbackPath, nil, owner, origin), 409)
	// Commit a newer healthy execution with a fresh receipt before rolling back.
	next.IdempotencyKey = uuid.NewString()
	d, e = store.StartWindows(ctx, actor, p, planID, next, target, auth, a.config.VaultKey)
	if e != nil {
		t.Fatal(e)
	}
	pexec.Preparation = d.Request.Query()
	f = d.Request.Files
	if e = with(func(c context.Context, r projectrelease.WindowsRun) error {
		return store.MarkWindowsPrepared(c, r, pexec)
	}); e != nil {
		t.Fatal(e)
	}
	m.Request = pexec
	m.QueryID = uuid.NewString()
	m.IssuedAt = f.IssuedAt
	m.Deadline = f.Deadline
	body, _ = json.Marshal(pexec)
	sum = sha256.Sum256(body)
	at = time.Now().UTC()
	receipt.Binding = f.Binding
	receipt.RequestSHA256 = hex.EncodeToString(sum[:])
	receipt.Revision = 2
	receipt.StartedAt = f.IssuedAt
	receipt.FinishedAt = &at
	receipt.ObservedAt = at
	receipt.QueryID = m.QueryID
	ver.AttemptID = f.Binding.RequestID
	body, _ = json.Marshal(receipt)
	if e = with(func(c context.Context, r projectrelease.WindowsRun) error {
		return store.FinishWindows(c, actor, r, m, body)
	}); e != nil {
		t.Fatal(e)
	}
	config.Process.Arguments = []string{"CURRENT_ROLLBACK_ARGUMENT"}
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 4, Config: config}, owner, origin), 204)
	preview := call(t, srv.URL, "GET", rollbackPath, nil, owner, origin)
	expect(t, preview, 200)
	var info projectrelease.ServiceRollbackInfo
	decodeTest(t, preview.body, &info)
	if info.CurrentRevision != 2 || info.SourceRevision != 1 || info.UnitVersion != 5 || info.ArtifactSHA256 != f.ArtifactSHA256 {
		t.Fatal(info)
	}
	prepare := projectrelease.ServiceRollbackInput{UnitVersion: 5, CurrentRevision: 1, IdempotencyKey: uuid.NewString()}
	expect(t, call(t, srv.URL, "POST", rollbackPath, prepare, owner, origin), 409)
	prepare.CurrentRevision = 2
	created := call(t, srv.URL, "POST", rollbackPath, prepare, owner, origin)
	expect(t, created, 200)
	var rollback projectrelease.ReleasePlanDetail
	decodeTest(t, created.body, &rollback)
	if rollback.ID == planID || rollback.Snapshot.Artifact.SHA256 != f.ArtifactSHA256 || rollback.Snapshot.Runtime.Process.Arguments[0] != "CURRENT_ROLLBACK_ARGUMENT" {
		t.Fatal(rollback)
	}
	replay := call(t, srv.URL, "POST", rollbackPath, prepare, owner, origin)
	expect(t, replay, 200)
	if object(t, replay)["id"] != rollback.ID {
		t.Fatal("rollback plan duplicated")
	}
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM release_windows_runs WHERE plan_id=$1`, rollback.ID).Scan(&count); e != nil || count != 0 {
		t.Fatal("created plan dispatched", e)
	}
	if _, e = pool.Exec(ctx, `UPDATE release_service_instances SET revision=revision+1 WHERE asset_id=$1 AND unit_id=$2`, asset, u); e != nil {
		t.Fatal(e)
	}
	next.IdempotencyKey = uuid.NewString()
	next.SnapshotSHA256 = rollback.SnapshotSHA256
	if _, e = store.StartWindows(ctx, actor, p, rollback.ID, next, target, auth, a.config.VaultKey); !errors.Is(e, fault.Conflict) {
		t.Fatal("stale rollback admitted", e)
	}
	if _, e = pool.Exec(ctx, `UPDATE release_service_instances SET revision=$3 WHERE asset_id=$1 AND unit_id=$2`, asset, u, info.CurrentRevision); e != nil {
		t.Fatal(e)
	}
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM release_plan_reviews WHERE plan_id=$1`, rollback.ID).Scan(&count); e != nil || count != 0 {
		t.Fatal("historical review copied", e)
	}
	dispatch, e := store.StartWindows(ctx, actor, p, rollback.ID, next, target, auth, a.config.VaultKey)
	if e != nil || dispatch.Run.PlanID != rollback.ID || dispatch.Request.Files.ArtifactSHA256 != info.ArtifactSHA256 {
		t.Fatal("fresh rollback dispatch", e)
	}
}
