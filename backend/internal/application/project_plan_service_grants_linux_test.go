//go:build linux

package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

// A CI pipeline may reuse its delivery UUID for separate target grants.
func TestProjectPlanServiceGrantIndependentReceipts(t *testing.T) {
	f := newPlanScheduleFixture(t)
	ctx := context.Background()
	f.success(t)
	secondDest := f.addProductionTarget(t, "other-production")
	var clientID string
	if err := f.app.db.Within(ctx, func(c context.Context) error {
		var e error
		clientID, _, e = f.app.identity.SaveOAuthClient(c, identity.OAuthClient{Name: "Two targets", Enabled: true, ClientCredentials: true, Scopes: []string{"service"}}, false)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	create := func(dest string) string {
		return postID(t, f.srv, f.base+"/plan-service-grants", projectrelease.PlanServiceGrantInput{Name: "production", ClientID: clientID, UnitID: dest, SourcePlanID: f.file.Plan}, f.owner)
	}
	one, two := create(f.dest), create(secondDest)
	key := uuid.NewString()
	service := projectrelease.New(f.app.db)
	deliver := func(grant string) (projectrelease.PromotionDraftReceipt, error) {
		var out projectrelease.PromotionDraftReceipt
		err := f.app.db.Within(ctx, func(c context.Context) error {
			g, e := service.LockPlanServiceGrant(c, grant, clientID)
			if e != nil {
				return e
			}
			subject, e := f.app.identity.Subject(c, g.ActorID)
			if e != nil {
				return e
			}
			out, e = service.DeliverPlanServiceGrant(c, g, key, f.app.promotionAssetAccess(&subject.User, "127.0.0.1"))
			return e
		})
		return out, err
	}
	first, err := deliver(one)
	if err != nil || first.Replayed || first.PlanID == "" {
		t.Fatal(first, err)
	}
	second, err := deliver(two)
	if err != nil || second.Replayed || second.PlanID == "" || first.PlanID == second.PlanID {
		t.Fatal(second, err)
	}
	expect(t, call(t, f.srv.URL, "DELETE", f.base+"/plans/"+first.PlanID, nil, f.owner, origin), 204)
	if _, err := deliver(one); !errors.Is(err, fault.Conflict) {
		t.Fatal("deleted grant draft was replayable", err)
	}
	replayed, err := deliver(two)
	if err != nil || !replayed.Replayed || replayed.PlanID != second.PlanID {
		t.Fatal(replayed, err)
	}
}

func TestProjectPlanServiceGrantManagement(t *testing.T) {
	f := newPlanScheduleFixture(t)
	ctx := context.Background()
	path := f.base + "/plan-service-grants"
	client := func(name string, enabled, credentials bool, scope string) string {
		t.Helper()
		var id string
		err := f.app.db.Within(ctx, func(c context.Context) error {
			var e error
			id, _, e = f.app.identity.SaveOAuthClient(c, identity.OAuthClient{Name: name, Enabled: enabled, ClientCredentials: credentials, RedirectURIs: []string{"https://example.test/callback"}, Scopes: []string{scope}}, false)
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	allowedClient := client("CI granted", true, true, "service")
	in := projectrelease.PlanServiceGrantInput{Name: "CI 发布草案", ClientID: allowedClient, SourcePlanID: f.file.Plan, UnitID: f.dest}
	create := func(candidate projectrelease.PlanServiceGrantInput) result {
		return call(t, f.srv.URL, "POST", path, candidate, f.owner, origin)
	}
	for _, id := range []string{uuid.NewString(), client("inactive", false, true, "service"), client("no service scope", true, true, "openid"), client("browser only", true, false, "service")} {
		v := in
		v.ClientID = id
		expect(t, create(v), 403)
	}
	invalid := in
	invalid.ClientID = "not-a-client"
	expect(t, create(invalid), 422)
	invalid = in
	invalid.UnitID = f.file.Unit
	expect(t, create(invalid), 409)
	invalid = in
	invalid.SourcePlanID = uuid.NewString()
	expect(t, create(invalid), 404)
	expect(t, call(t, f.srv.URL, "POST", path, in, f.owner, ""), 403)
	role := postID(t, f.srv, "/api/admin/roles", map[string]any{"name": "service-grant editor", "permissions": []string{"project.manage"}}, f.owner)
	postID(t, f.srv, "/api/admin/users", userInput("svc-grant-editor", []string{role}, nil), f.owner)
	addProjectMember(t, f.srv, f.owner, f.file.Project, "svc-grant-editor", "maintainer")
	editor := loginAs(t, f.srv, "svc-grant-editor")
	expect(t, call(t, f.srv.URL, "GET", path, nil, editor, origin), 403)
	expect(t, call(t, f.srv.URL, "POST", path, in, editor, origin), 403)
	created := create(in)
	expect(t, created, 200)
	grant := object(t, created)["id"].(string)
	expect(t, create(in), 409)
	list := call(t, f.srv.URL, "GET", path, nil, f.owner, origin)
	expect(t, list, 200)
	if object(t, list)["canManage"] != true || strings.Contains(string(list.body), "secret") || strings.Contains(string(list.body), "token") {
		t.Fatal("unexpected grant metadata")
	}
	expect(t, call(t, f.srv.URL, "DELETE", f.base+"/plans/"+f.file.Plan, nil, f.owner, origin), 409)
	service := projectrelease.New(f.app.db)
	lock := func(grantID, clientID string) error {
		return f.app.db.Within(ctx, func(c context.Context) error { _, e := service.LockPlanServiceGrant(c, grantID, clientID); return e })
	}
	checkLock := func(grantID, clientID string, allow bool) {
		t.Helper()
		err := lock(grantID, clientID)
		if allow && err != nil || !allow && !errors.Is(err, fault.Denied) {
			t.Fatal("unexpected grant result", err)
		}
	}
	checkLock(grant, allowedClient, true)
	checkLock(grant, uuid.NewString(), false)
	f.exec(t, "UPDATE oauth_clients SET enabled=false WHERE id=$1", allowedClient)
	checkLock(grant, allowedClient, false)
	f.exec(t, "UPDATE oauth_clients SET enabled=true,scopes=ARRAY['openid'] WHERE id=$1", allowedClient)
	checkLock(grant, allowedClient, false)
	f.exec(t, "UPDATE oauth_clients SET scopes=ARRAY['service'] WHERE id=$1", allowedClient)
	checkLock(grant, allowedClient, true)
	revoke := path + "/" + grant + "/revoke"
	expect(t, call(t, f.srv.URL, "POST", revoke, map[string]int{"version": 2}, f.owner, origin), 409)
	expect(t, call(t, f.srv.URL, "POST", revoke, map[string]int{"version": 1}, editor, origin), 403)
	f.exec(t, "UPDATE release_projects SET archived=true WHERE id=$1", f.file.Project)
	checkLock(grant, allowedClient, false)
	expect(t, create(in), 409)
	expect(t, call(t, f.srv.URL, "POST", revoke, map[string]int{"version": 1}, f.owner, origin), 200)
	f.exec(t, "UPDATE release_projects SET archived=false WHERE id=$1", f.file.Project)
	checkLock(grant, allowedClient, false)
	in.Name = "恢复前的授权"
	restore := postID(t, f.srv, path, in, f.owner)
	checkLock(restore, allowedClient, true)
	if err := f.app.QuarantineRestoredState(ctx, "service-grant-management", "control-plane"); err != nil {
		t.Fatal(err)
	}
	checkLock(restore, allowedClient, false)
	f.owner = loginAs(t, f.srv, "accept-admin")
	expect(t, call(t, f.srv.URL, "DELETE", f.base+"/plans/"+f.file.Plan, nil, f.owner, origin), 204)
	history := readTargets(t, f.srv, f.owner, path)
	for _, v := range history["items"].([]any) {
		row := v.(map[string]any)
		if row["sourcePlanId"] != "" || row["enabled"] != false || row["version"] != float64(2) {
			t.Fatal("unexpected historical grant")
		}
	}
}
