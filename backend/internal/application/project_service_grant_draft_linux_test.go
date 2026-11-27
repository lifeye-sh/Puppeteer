//go:build linux

package application

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/authorization"
	"puppeteer/backend/internal/modules/projectrelease"
)

func TestNativeProjectServiceGrantDraftShape(t *testing.T) {
	id := "799f164f-9b7e-4c74-af58-93ce3a2dad2f"
	path := "/api/project-service-grants/" + id + "/drafts"
	token := "Bearer " + strings.Repeat("1", 64)
	for _, tc := range []struct {
		name, method, path string
		header             http.Header
		accept             bool
	}{
		{"canonical", "POST", path, nil, true},
		{"read", "GET", path, nil, false},
		{"different-route", "POST", path + "/another", nil, false},
		{"upper-id", "POST", strings.Replace(path, id, strings.ToUpper(id), 1), nil, false},
		{"escape", "POST", strings.Replace(path, "drafts", "%64rafts", 1), nil, false},
		{"query", "POST", path + "?extra=1", nil, false},
		{"empty-query", "POST", path + "?", nil, false},
		{"cookie", "POST", path, http.Header{"Cookie": {""}}, false},
		{"origin", "POST", path, http.Header{"Origin": {""}}, false},
		{"double-auth", "POST", path, http.Header{"Authorization": {token, token}}, false},
		{"no-auth", "POST", path, http.Header{"Authorization": {""}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, path, nil)
			r.URL, _ = url.ParseRequestURI(tc.path)
			r.Header.Set("Authorization", token)
			for k, v := range tc.header {
				r.Header[k] = v
			}
			if nativeProjectServiceGrantDraft(r) != tc.accept {
				t.Fatal("unexpected machine route eligibility")
			}
		})
	}
}

func serviceGrantHTTP(t *testing.T, srv *httptest.Server, req *http.Request) result {
	t.Helper()
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return result{status: res.StatusCode, body: body}
}

func serviceGrantOAuth(t *testing.T, f *planScheduleFixture, id, secret, action string, form url.Values) result {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", f.srv.URL+"/api/oidc/server/"+action, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(id, secret)
	return serviceGrantHTTP(t, f.srv, req)
}

func TestProjectPlanServiceGrantMachineLifecycle(t *testing.T) {
	f := newPlanScheduleFixture(t)
	f.success(t)
	settings, err := f.app.identity.OAuthSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://backend.localhost:5174"
	f.app.config.AllowedOrigins = append(f.app.config.AllowedOrigins, issuer)
	expect(t, call(t, f.srv.URL, "PUT", "/api/admin/oauth-server", map[string]any{"issuer": issuer, "enabled": true, "nativeEnabled": true, "version": settings.Version, "password": testPassword}, f.owner, origin), 200)
	// The native user token is valid on its own endpoint and must still be
	// rejected for a service grant.
	userToken := nativeFixtureToken(t, f.app, f.owner, []string{"assets:read"})
	userReq, err := http.NewRequestWithContext(t.Context(), "GET", f.srv.URL+"/api/native/v1/assets", nil)
	if err != nil {
		t.Fatal(err)
	}
	userReq.Header.Set("Authorization", "Bearer "+userToken)
	expect(t, serviceGrantHTTP(t, f.srv, userReq), 200)
	cfg := map[string]any{"name": "release service", "redirectUris": []string{"https://release.example/callback"}, "scopes": []string{"service"}, "clientCredentials": true, "enabled": true, "password": testPassword}
	client := func(name string) (string, string) {
		t.Helper()
		cfg["name"] = name
		r := call(t, f.srv.URL, "POST", "/api/admin/oauth-clients", cfg, f.owner, origin)
		if r.status != 200 {
			t.Fatalf("OAuth client registration status %d", r.status)
		}
		v := object(t, r)
		return v["id"].(string), v["secret"].(string)
	}
	id, secret := client("source client")
	other, otherSecret := client("another client")
	issue := func(id, secret string) string {
		t.Helper()
		r := serviceGrantOAuth(t, f, id, secret, "token", url.Values{"grant_type": {"client_credentials"}, "scope": {"service"}})
		if r.status != 200 {
			t.Fatalf("OAuth token issuance status %d", r.status)
		}
		v := object(t, r)
		if v["token_type"] != "Bearer" || v["scope"] != "service" || v["refresh_token"] != nil {
			t.Fatal("unexpected service grant")
		}
		return v["access_token"].(string)
	}
	token := issue(id, secret)
	otherToken := issue(other, otherSecret)
	path := f.base + "/plan-service-grants"
	in := projectrelease.PlanServiceGrantInput{Name: "build to production", UnitID: f.dest, SourcePlanID: f.file.Plan, ClientID: id}
	grant := postID(t, f.srv, path, in, f.owner)
	key := uuid.NewString()
	body := `{"idempotencyKey":"` + key + `"}`
	send := func(grantID, bearer, raw string, change func(*http.Request)) result {
		t.Helper()
		req, e := http.NewRequestWithContext(t.Context(), "POST", f.srv.URL+"/api/project-service-grants/"+grantID+"/drafts", strings.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if change != nil {
			change(req)
		}
		return serviceGrantHTTP(t, f.srv, req)
	}
	deliver := func() result { return send(grant, token, body, nil) }

	expect(t, send(grant, userToken, body, nil), 401)
	personal := call(t, f.srv.URL, "POST", "/api/account/api-keys", map[string]any{"name": "personal reader", "password": testPassword, "days": 2, "scopes": []string{"profile.read"}}, f.owner, origin)
	if personal.status != http.StatusCreated {
		t.Fatalf("personal API key creation status %d", personal.status)
	}
	expect(t, send(grant, object(t, personal)["secret"].(string), body, nil), 403)
	expect(t, send(grant, "", body, func(r *http.Request) { r.AddCookie(f.owner); r.Header.Set("Origin", origin) }), 403)
	expect(t, send(grant, token, body, func(r *http.Request) { r.Header.Set("Origin", origin) }), 403)
	expect(t, send(grant, token, body, func(r *http.Request) { r.AddCookie(f.owner) }), 403)
	expect(t, send(grant, otherToken, body, nil), 403)
	expect(t, send(uuid.NewString(), token, body, nil), 403)
	for _, bad := range []string{
		strings.Replace(body, "}", `,"projectId":"`+uuid.NewString()+`"}`, 1),
		strings.Replace(body, "}", `,"unitId":"`+f.file.Unit+`"}`, 1),
		strings.Replace(body, "}", `,"idempotencyKey":"`+uuid.NewString()+`"}`, 1),
		strings.Replace(body, key, "799F164F-9B7E-4C74-AF58-93CE3A2DAD2F", 1),
	} {
		expect(t, send(grant, token, bad, nil), 422)
	}
	otherProject := postID(t, f.srv, "/api/projects", map[string]any{"slug": "other-machine", "name": "Other project"}, f.owner)
	expect(t, call(t, f.srv.URL, "POST", "/api/projects/"+otherProject+"/plan-service-grants", in, f.owner, origin), 404)

	f.app.config.ProjectReleaseDisabled = true
	expect(t, deliver(), 403)
	f.app.config.ProjectReleaseDisabled = false
	resume, err := f.app.beginMaintenance(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	frozen := deliver()
	resume()
	expect(t, frozen, 503)

	first := deliver()
	expect(t, first, 200)
	second := deliver()
	expect(t, second, 200)
	plan := object(t, first)["planId"].(string)
	if plan == "" || object(t, first)["replayed"] != false || object(t, second)["planId"] != plan || object(t, second)["replayed"] != true {
		t.Fatal("idempotent machine receipt mismatch")
	}
	record := readTargets(t, f.srv, f.owner, f.base+"/plans/"+plan)
	if record["status"] != "draft" || record["promotionSourcePlanId"] != f.file.Plan {
		t.Fatal("unexpected plan or source")
	}
	var audits, plans, reviews, runs int
	err = f.pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM operation_logs WHERE action='project.plan_service_grants.delivered' AND actor_id=$1::uuid
		 AND details->>'delegatorId'=$1::text AND details->>'clientId'=$2 AND details->>'grantId'=$3 AND details->>'planId'=$4),
		(SELECT count(*) FROM release_plans WHERE unit_id=$5),(SELECT count(*) FROM release_plan_reviews WHERE plan_id=$4::uuid),
		(SELECT count(*) FROM release_file_runs WHERE unit_id=$5)`, f.file.Actor, id, grant, plan, f.dest).Scan(&audits, &plans, &reviews, &runs)
	if err != nil || audits != 1 || plans != 1 || reviews != 0 || runs != 0 {
		t.Fatalf("audits=%d plans=%d reviews=%d runs=%d: %v", audits, plans, reviews, runs, err)
	}

	f.exec(t, "UPDATE users SET status='disabled' WHERE id=$1", f.file.Actor)
	expect(t, deliver(), 403)
	f.exec(t, "UPDATE users SET status='enabled' WHERE id=$1", f.file.Actor)
	// Even an already delivered key must observe an asset policy using the
	// machine caller's trusted ingress address, independently of registration.
	const blockedIP = "203.0.113.81"
	config := map[string]json.RawMessage{"ip-extractor": json.RawMessage(`"x-forwarded-for"`), "ip-trust-list": json.RawMessage(`"127.0.0.1/32"`)}
	err = f.app.db.Within(t.Context(), func(c context.Context) error {
		_, e := f.app.system.SaveConfiguration(c, nil, config, f.file.Actor)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	postID(t, f.srv, "/api/admin/policies/access-policy", authorization.PolicyDocument{
		Name: "deny external service IP", Enabled: true, UserIDs: []string{f.file.Actor}, ResourceIDs: []string{f.file.Asset},
		Mode: "blacklist", Timezone: "UTC", Rules: []authorization.Rule{{Name: "restricted source", Enabled: true, Action: "reject", IPs: []string{blockedIP + "/32"}}},
	}, f.owner)
	expect(t, send(grant, token, body, func(r *http.Request) { r.Header.Set("X-Forwarded-For", blockedIP) }), 403)
	expect(t, deliver(), 200)
	expect(t, serviceGrantOAuth(t, f, id, secret, "revoke", url.Values{"token": {token}}), 200)
	expect(t, deliver(), 401)
	token = issue(id, secret)
	expect(t, deliver(), 200)
	cfg["name"], cfg["enabled"], cfg["version"] = "source client", false, 1
	expect(t, call(t, f.srv.URL, "PUT", "/api/admin/oauth-clients/"+id, cfg, f.owner, origin), 200)
	expect(t, deliver(), 401)
	cfg["enabled"], cfg["version"] = true, 2
	expect(t, call(t, f.srv.URL, "PUT", "/api/admin/oauth-clients/"+id, cfg, f.owner, origin), 200)
	token = issue(id, secret)
	expect(t, call(t, f.srv.URL, "POST", path+"/"+grant+"/revoke", map[string]int{"version": 1}, f.owner, origin), 200)
	expect(t, deliver(), 403)
	// A source revision may have only one active promotion to this unit.
	expect(t, call(t, f.srv.URL, "DELETE", f.base+"/plans/"+plan, nil, f.owner, origin), 204)
	role := postID(t, f.srv, "/api/admin/roles", map[string]any{"name": "delegated owner", "permissions": []string{"project.manage"}}, f.owner)
	delegate := postID(t, f.srv, "/api/admin/users", userInput("machine-owner", []string{role}, nil), f.owner)
	assetGrant := postID(t, f.srv, "/api/admin/grants", map[string]any{"userId": delegate, "resourceId": f.file.Asset}, f.owner)
	f.exec(t, "UPDATE release_projects SET owner_id=$1 WHERE id=$2", delegate, f.file.Project)
	editor := loginAs(t, f.srv, "machine-owner")
	in.Name = "delegated production draft"
	delegatedGrant := postID(t, f.srv, path, in, editor)
	delegated := func() result { return send(delegatedGrant, token, body, nil) }
	expect(t, delegated(), 200)
	f.exec(t, "DELETE FROM role_permissions WHERE role_id=$1 AND action='project.manage'", role)
	expect(t, delegated(), 403)
	f.exec(t, "INSERT INTO role_permissions(role_id,action) VALUES($1,'project.manage')", role)
	expect(t, call(t, f.srv.URL, "DELETE", "/api/admin/grants/"+assetGrant, nil, f.owner, origin), 204)
	expect(t, delegated(), 403)
}
