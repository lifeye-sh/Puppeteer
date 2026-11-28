package application

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

func enrolledProbeAgent(t *testing.T, srv *httptest.Server, owner *http.Cookie) agent.Config {
	t.Helper()
	r := call(t, srv.URL, "POST", "/api/admin/agent-registration-tokens", map[string]any{"name": "probe fixture", "networkScope": map[string]any{"cidrs": []string{"127.0.0.1/32"}, "ports": []int{22}}}, owner, origin)
	expect(t, r, 201)
	r = call(t, srv.URL, "POST", "/api/agent/v1/enroll", connectivity.Enrollment{RegistrationToken: object(t, r)["token"].(string), Name: "probe fixture", OS: runtime.GOOS, Arch: runtime.GOARCH, Version: "probe-fixture"}, nil, "")
	expect(t, r, 201)
	v := object(t, r)
	ca := filepath.Join(t.TempDir(), "probe-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	return agent.Config{Endpoint: srv.URL, AgentID: v["agentId"].(string), DeviceKey: v["deviceKey"].(string), CAFile: ca}
}
func startProbeAgent(t *testing.T, c agent.Config) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- agent.RunConnection(ctx, c, func(int64) { close(ready) }) }()
	select {
	case <-ready:
	case e := <-done:
		cancel()
		t.Fatal("probe agent rejected", e)
	case <-time.After(8 * time.Second):
		cancel()
		t.Fatal("probe agent not ready")
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("agent did not stop")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}
func rejectProbeAgent(t *testing.T, c agent.Config) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ready := false
	err := agent.RunConnection(ctx, c, func(int64) { ready = true })
	if ready || err == nil {
		t.Fatal("unsafe agent handshake accepted")
	}
}

func TestProjectProbeAgentTLSAndBinding(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "probe-agent-tls")
	base := "/api/projects/" + f.Project
	response := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, response, 200)
	plan := object(t, response)
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	c := enrolledProbeAgent(t, srv, owner)
	c.ProbeAssetID = f.Asset
	// Device-authenticated self-assertion is insufficient without the operator binding.
	rejectProbeAgent(t, c)
	if e := a.bindAgentProbe(ctx, actor, c.AgentID, f.Asset, 1, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	stop := startProbeAgent(t, c)
	target, e := a.connectivity.ResolveAgentProbe(ctx, f.Asset)
	if e != nil {
		t.Fatal(e)
	}
	if target.AgentID != c.AgentID || target.Capability.Platform != projectrunner.LocalPlatform() {
		t.Fatal("wrong resolved identity")
	}
	s := a.projectProbeStore()
	auth := a.projectProbeAuthorization("127.0.0.1")
	run, e := s.Enqueue(ctx, actor, f.Project, plan["id"].(string), projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}, auth)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.runProjectProbe(ctx, actor, f.Project, run.ID, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	got, e := s.Get(ctx, actor, f.Project, run.ID, auth)
	if e != nil || got.State != projectrunner.Succeeded || got.Receipt == nil || got.Receipt.Evidence.Platform != projectrunner.LocalPlatform() {
		t.Fatal("live probe did not persist evidence", got, e)
	}
	if got.Request.Binding.RunnerID != c.AgentID || got.Receipt.Binding.TargetID != f.Asset {
		t.Fatal("unbound evidence")
	}
	if e = a.runProjectProbe(ctx, actor, f.Project, run.ID, "127.0.0.1"); !errors.Is(e, fault.Conflict) {
		t.Fatal("completed probe reran", e)
	}
	// The live Agent also rejects a replay if a caller bypasses the run store.
	if _, e = a.connectivity.ProbeHost(ctx, target, *got.Request, func(context.Context) error { return nil }); e == nil {
		t.Fatal("wire replay accepted")
	}
	bad := *got.Request
	bad.Binding.TargetID = uuid.NewString()
	if _, e = a.connectivity.ProbeHost(ctx, target, bad, func(context.Context) error { return nil }); !errors.Is(e, fault.Denied) {
		t.Fatal("different asset accepted", e)
	}
	// Registry edits invalidate the operator assertion until explicitly rebound.
	if _, e = pool.Exec(ctx, `UPDATE resource_registry SET version=version+1 WHERE id=$1`, f.Asset); e != nil {
		t.Fatal(e)
	}
	if _, e = a.connectivity.ResolveAgentProbe(ctx, f.Asset); e == nil {
		t.Fatal("asset edit retained old binding")
	}
	if e = a.connectivity.CheckAgentProbe(ctx, target); e == nil {
		t.Fatal("stale binding accepted")
	}
	stop()
	if e = a.bindAgentProbe(ctx, actor, c.AgentID, f.Asset, 2, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	startProbeAgent(t, c)
	if e = a.connectivity.CheckAgentProbe(ctx, target); e == nil {
		t.Fatal("old connection epoch accepted")
	}
	if _, e = a.connectivity.ResolveAgentProbe(ctx, f.Asset); e != nil {
		t.Fatal(e)
	}
	if e = a.QuarantineRestoredState(ctx, "probe-agent-restore"); e != nil {
		t.Fatal(e)
	}
	var detached bool
	if e = pool.QueryRow(ctx, `SELECT probe_asset_id IS NULL AND probe_asset_version IS NULL AND revoked_at IS NOT NULL FROM agent_gateway_configs WHERE id=$1`, c.AgentID).Scan(&detached); e != nil || !detached {
		t.Fatal("restored binding remained enabled", e)
	}
}

func TestProjectProbeAgentOptInAndDispatchFailure(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "probe-agent-failure")
	base := "/api/projects/" + f.Project
	response := call(t, srv.URL, "POST", base+"/plans", f.Input, owner, origin)
	expect(t, response, 200)
	plan := object(t, response)
	var actor string
	if e := pool.QueryRow(ctx, `SELECT owner_id FROM release_projects WHERE id=$1`, f.Project).Scan(&actor); e != nil {
		t.Fatal(e)
	}
	c := enrolledProbeAgent(t, srv, owner)
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_probe_binding() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='agent.probe.binding.changed' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_probe_binding BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_probe_binding();`); e != nil {
		t.Fatal(e)
	}
	if e := a.bindAgentProbe(ctx, actor, c.AgentID, f.Asset, 1, "127.0.0.1"); e == nil {
		t.Fatal("binding audit failed open")
	}
	var absent bool
	if e := pool.QueryRow(ctx, `SELECT probe_asset_id IS NULL AND probe_binding_version=1 FROM agent_gateway_configs WHERE id=$1`, c.AgentID).Scan(&absent); e != nil || !absent {
		t.Fatal("binding audit failed to roll back", e)
	}
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_probe_binding ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	if e := a.bindAgentProbe(ctx, actor, c.AgentID, f.Asset, 1, "127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	if e := a.bindAgentProbe(ctx, actor, c.AgentID, f.Asset, 1, "127.0.0.1"); !errors.Is(e, fault.Conflict) {
		t.Fatal("stale binding version", e)
	}
	other := enrolledProbeAgent(t, srv, owner)
	if e := a.bindAgentProbe(ctx, actor, other.AgentID, f.Asset, 1, "127.0.0.1"); e == nil {
		t.Fatal("asset has multiple probe agents")
	}
	wrong := c
	wrong.DeviceKey = strings.Repeat("0", 64)
	rejectProbeAgent(t, wrong)
	legacyStop := startProbeAgent(t, c)
	if !a.connectivity.AgentDialReady(c.AgentID) {
		t.Fatal("legacy dial disabled")
	}
	if _, e := a.connectivity.ResolveAgentProbe(ctx, f.Asset); e == nil {
		t.Fatal("default probe opt-in")
	}
	legacyStop()
	wrong = c
	wrong.ProbeAssetID = uuid.NewString()
	rejectProbeAgent(t, wrong)
	c.ProbeAssetID = f.Asset
	startProbeAgent(t, c)
	s := a.projectProbeStore()
	auth := a.projectProbeAuthorization("127.0.0.1")
	run, e := s.Enqueue(ctx, actor, f.Project, plan["id"].(string), projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}, auth)
	if e != nil {
		t.Fatal(e)
	}
	// Deterministic interruption between durable dispatch and network send.
	if _, e = pool.Exec(ctx, `CREATE FUNCTION revoke_probe_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='project.probes.dispatched' THEN UPDATE agent_gateway_configs SET revoked_at=now(),connection_epoch=connection_epoch+1; END IF; RETURN NEW; END $$; CREATE TRIGGER revoke_probe_dispatch BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION revoke_probe_dispatch();`); e != nil {
		t.Fatal(e)
	}
	if e = a.runProjectProbe(ctx, actor, f.Project, run.ID, "127.0.0.1"); e == nil {
		t.Fatal("revoked agent completed")
	}
	got, e := s.Get(ctx, actor, f.Project, run.ID, auth)
	if e != nil || got.State != projectrunner.Unknown || got.Receipt != nil {
		t.Fatal("transport failure not unknown", got, e)
	}
	if e = s.Interrupt(ctx, f.Project, run.ID, uuid.NewString()); !errors.Is(e, fault.Denied) {
		t.Fatal("invalid claim changed uncertainty", e)
	}
	if _, e = s.Enqueue(ctx, actor, f.Project, plan["id"].(string), projectrelease.ProbeRunInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan["snapshotSha256"].(string), AssetID: f.Asset}, auth); !errors.Is(e, fault.Conflict) {
		t.Fatal("unknown hold released", e)
	}
}
