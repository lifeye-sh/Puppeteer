package application

import (
	"context"
	"github.com/google/uuid"
	"net/http"
	"strings"
	"testing"
)

func TestAgentProbeBindingHTTP(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	admin := loginAs(t, srv, "accept-admin")
	cfg := enrolledProbeAgent(t, srv, admin)
	path := "/api/admin/agent-gateways/" + cfg.AgentID + "/probe-binding"
	cred := postID(t, srv, "/api/admin/credentials", credInput("probe binding credential"), admin)
	assetInput := assetInput("probe binding host", cred, "")
	assetInput["host"] = "192.0.2.12"
	asset := postID(t, srv, "/api/admin/assets", assetInput, admin)
	postID(t, srv, "/api/admin/users", userInput("probe-ordinary", nil, nil), admin)
	ordinary := loginAs(t, srv, "probe-ordinary")
	get := func(cookie *http.Cookie) map[string]any {
		t.Helper()
		r := call(t, srv.URL, "GET", path, nil, cookie, origin)
		expect(t, r, 200)
		return object(t, r)
	}
	body := func(version, assetVersion int64) map[string]any {
		return map[string]any{"assetId": asset, "assetVersion": assetVersion, "version": version, "confirmSameHost": true, "password": testPassword}
	}
	for _, route := range []string{path, path + "/assets"} {
		expect(t, call(t, srv.URL, "GET", route, nil, nil, origin), 401)
		expect(t, call(t, srv.URL, "GET", route, nil, ordinary, origin), 403)
	}
	expect(t, call(t, srv.URL, "PUT", path, body(1, 1), nil, origin), 401)
	expect(t, call(t, srv.URL, "PUT", path, body(1, 1), ordinary, origin), 403)
	expect(t, call(t, srv.URL, "PUT", path, body(1, 1), admin, "https://untrusted.invalid"), 403)
	if get(admin)["status"] != "unbound" {
		t.Fatal("not opt out")
	}
	for _, value := range []any{nil, "missing"} {
		invalid := body(1, 1)
		if value == nil {
			invalid["assetId"] = nil
		} else {
			delete(invalid, "assetId")
		}
		expect(t, call(t, srv.URL, "PUT", path, invalid, admin, origin), 422)
	}
	candidates := call(t, srv.URL, "GET", path+"/assets?current=1&pageSize=10", nil, admin, origin)
	expect(t, candidates, 200)
	if !strings.Contains(string(candidates.body), asset) || strings.Contains(string(candidates.body), "credentialId") {
		t.Fatal("unsafe candidates", string(candidates.body))
	}
	expect(t, call(t, srv.URL, "GET", path+"/assets?current=1000001", nil, admin, origin), 422)
	invalid := body(1, 1)
	invalid["confirmSameHost"] = false
	expect(t, call(t, srv.URL, "PUT", path, invalid, admin, origin), 422)
	invalid = body(1, 1)
	invalid["password"] = "incorrect"
	expect(t, call(t, srv.URL, "PUT", path, invalid, admin, origin), 400)
	expect(t, call(t, srv.URL, "PUT", path, body(1, 2), admin, origin), 409)
	expect(t, call(t, srv.URL, "PUT", path, body(1, 1), admin, origin), 204)
	view := get(admin)
	if view["version"] != float64(2) || view["status"] != "awaiting_agent" {
		t.Fatal(view)
	}
	if _, e := pool.Exec(ctx, `UPDATE resource_registry SET enabled=false WHERE id=$1`, asset); e != nil {
		t.Fatal(e)
	}
	raw := call(t, srv.URL, "GET", path, nil, admin, origin)
	expect(t, raw, 200)
	if strings.Contains(string(raw.body), asset) || strings.Contains(string(raw.body), "192.0.2.12") || object(t, raw)["status"] != "asset_unavailable" {
		t.Fatal("asset leaked", string(raw.body))
	}
	expect(t, call(t, srv.URL, "PUT", path, body(2, 1), admin, origin), 403)
	if _, e := pool.Exec(ctx, `UPDATE resource_registry SET enabled=true WHERE id=$1`, asset); e != nil {
		t.Fatal(e)
	}
	for _, secret := range []string{cfg.DeviceKey, "credentialHash", "claimToken", "connectionEpoch", "networkScope"} {
		if strings.Contains(string(call(t, srv.URL, "GET", path, nil, admin, origin).body), secret) {
			t.Fatal("private field leaked")
		}
	}
	cfg.ProbeAssetID = asset
	stop := startProbeAgent(t, cfg)
	if get(admin)["status"] != "ready" {
		t.Fatal("live channel not ready")
	}
	// Failed audit must roll back binding/epoch and leave the live channel intact.
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_binding_http() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='agent.probe.binding.changed' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_binding_http BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_binding_http();`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "PUT", path, body(2, 1), admin, origin), 503)
	if get(admin)["version"] != float64(2) || !a.connectivity.AgentDialReady(cfg.AgentID) {
		t.Fatal("failed transaction disconnected or changed binding")
	}
	if _, e := pool.Exec(ctx, `DROP TRIGGER reject_binding_http ON operation_logs`); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, `UPDATE resource_registry SET version=version+1 WHERE id=$1`, asset); e != nil {
		t.Fatal(e)
	}
	if get(admin)["status"] != "stale" {
		t.Fatal("asset drift hidden")
	}
	expect(t, call(t, srv.URL, "PUT", path, body(2, 1), admin, origin), 409)
	expect(t, call(t, srv.URL, "PUT", path, body(1, 2), admin, origin), 409)
	expect(t, call(t, srv.URL, "PUT", path, body(2, 2), admin, origin), 204)
	stop()
	// The raw immutable audit never includes credentials, password or asset host.
	var audit string
	if e := pool.QueryRow(ctx, `SELECT string_agg(details::text,'') FROM operation_logs WHERE action='agent.probe.binding.changed'`).Scan(&audit); e != nil {
		t.Fatal(e)
	}
	for _, private := range []string{testPassword, cfg.DeviceKey, "192.0.2.12"} {
		if strings.Contains(audit, private) {
			t.Fatal("audit leak")
		}
	}
	other := enrolledProbeAgent(t, srv, admin)
	otherPath := "/api/admin/agent-gateways/" + other.AgentID + "/probe-binding"
	expect(t, call(t, srv.URL, "PUT", otherPath, body(1, 2), admin, origin), 409)
	expect(t, call(t, srv.URL, "POST", "/api/admin/agent-gateways/"+cfg.AgentID+"/revoke", nil, admin, origin), 204)
	expect(t, call(t, srv.URL, "PUT", path, body(3, 2), admin, origin), 409)
	expect(t, call(t, srv.URL, "PUT", path, map[string]any{"assetId": "", "version": 3, "password": testPassword}, admin, origin), 204)
	if get(admin)["bound"] != false || get(admin)["status"] != "revoked" {
		t.Fatal("revoked binding not cleared")
	}
	expect(t, call(t, srv.URL, "PUT", otherPath, body(1, 2), admin, origin), 204)
	expect(t, call(t, srv.URL, "GET", "/api/admin/agent-gateways/"+uuid.NewString()+"/probe-binding", nil, admin, origin), 404)
}

func TestAgentProbeBindingFreshMFA(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	_, a, srv := r02Server(t, false)
	admin := loginAs(t, srv, "accept-admin")
	cfg := enrolledProbeAgent(t, srv, admin)
	cred := postID(t, srv, "/api/admin/credentials", credInput("probe MFA credential"), admin)
	asset := postID(t, srv, "/api/admin/assets", assetInput("probe MFA host", cred, ""), admin)
	path := "/api/admin/agent-gateways/" + cfg.AgentID + "/probe-binding"
	secret, _, admin := enroll(t, srv, admin)
	save := func(code string, version int, want int) {
		t.Helper()
		expect(t, call(t, srv.URL, "PUT", path, map[string]any{"assetId": asset, "assetVersion": 1, "version": version, "confirmSameHost": true, "password": testPassword, "totp": code}, admin, origin), want)
	}
	save("", 1, 400)
	save(consumedAdminTOTP(t, a, secret), 1, 400)
	code := freshAdminTOTP(t, a, secret)
	save(code, 1, 204)
	save(code, 2, 400)
	// A stale version cannot be retried by repeating the password proof.
	r := call(t, srv.URL, "GET", path, nil, admin, origin)
	expect(t, r, 200)
	if object(t, r)["version"] != float64(2) {
		t.Fatal("MFA replay changed binding")
	}
}
