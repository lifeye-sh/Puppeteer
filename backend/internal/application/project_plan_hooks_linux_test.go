//go:build linux

package application

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectPlanWebhookDraftLifecycle(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, app, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, app, srv, owner, "webhook")
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	base := "/api/projects/" + f.Project
	hooks := base + "/plan-webhooks"
	plans := base + "/plans"
	generated := generateTestSecret(t, srv, owner, base+"/secrets/generate", projectrelease.GenerateSecretInput{Name: "CI_PROMOTE", Purpose: "webhook", IdempotencyKey: uuid.NewString()})
	secret, secretID := generated.Value, generated.Secret.ID
	source := readTargets(t, srv, owner, plans+"/"+f.Plan)
	snap := source["snapshot"].(map[string]any)
	artifact := snap["artifact"].(map[string]any)
	component := artifact["componentId"].(string)
	env := postID(t, srv, base+"/environments", map[string]any{"slug": "prod", "name": "Production", "tier": "production"}, owner)
	unit := unitInput(component, env)
	unit["slug"], unit["mode"] = "api-prod", "files"
	dest := postID(t, srv, base+"/units", unit, owner)
	expect(t, call(t, srv.URL, "PUT", base+"/units/"+dest+"/artifact", projectrelease.UnitArtifactInput{Version: 1, ArtifactID: artifact["artifactId"].(string), SHA256: artifact["sha256"].(string)}, owner, origin), 204)
	postID(t, srv, base+"/units/"+dest+"/targets", map[string]any{"assetId": f.Asset, "version": 2}, owner)
	in := projectrelease.PlanWebhookInput{Name: "CI 生产晋级", UnitID: dest, SourcePlanID: f.Plan, SecretID: secretID, SecretVersion: 1}
	expect(t, call(t, srv.URL, "POST", hooks, in, owner, ""), 403)
	invalid := in
	invalid.UnitID = f.Unit
	expect(t, call(t, srv.URL, "POST", hooks, invalid, owner, origin), 409)
	invalid = in
	invalid.SecretID = postID(t, srv, base+"/secrets", projectrelease.SecretInput{Name: "CI_TOKEN", Purpose: "external", Value: strings.Repeat("x", 32)}, owner)
	expect(t, call(t, srv.URL, "POST", hooks, invalid, owner, origin), 422)
	invalid.SecretID = postID(t, srv, base+"/secrets", projectrelease.SecretInput{Name: "TOO_SHORT", Value: "fixture"}, owner)
	expect(t, call(t, srv.URL, "POST", hooks, invalid, owner, origin), 422)
	other := postID(t, srv, "/api/projects", map[string]any{"slug": "other-hook", "name": "Other"}, owner)
	invalid.SecretID = postID(t, srv, "/api/projects/"+other+"/secrets", projectrelease.SecretInput{Name: "OTHER", Value: secret}, owner)
	expect(t, call(t, srv.URL, "POST", hooks, invalid, owner, origin), 404)
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "hooks team", "permissions": []string{"project.manage"}}, owner)
	editorID := postID(t, srv, "/api/admin/users", userInput("hooks-editor", []string{role}, nil), owner)
	addProjectMember(t, srv, owner, f.Project, "hooks-editor", "maintainer")
	editor := loginAs(t, srv, "hooks-editor")
	expect(t, call(t, srv.URL, "GET", hooks, nil, editor, origin), 403)
	expect(t, call(t, srv.URL, "POST", hooks, in, editor, origin), 403)
	hook := postID(t, srv, hooks, in, owner)
	list := call(t, srv.URL, "GET", hooks, nil, owner, origin)
	expect(t, list, 200)
	if strings.Contains(string(list.body), secret) || object(t, list)["canManage"] != true {
		t.Fatal("unexpected rule metadata")
	}
	deleteSecret := func() result {
		return call(t, srv.URL, "DELETE", base+"/secrets/"+secretID+"?version=2", nil, owner, origin)
	}
	// Rotating the project secret does not silently change the pinned HMAC key.
	rotated := generateTestSecret(t, srv, owner, base+"/secrets/"+secretID+"/generate", projectrelease.GenerateSecretInput{Purpose: "webhook", Version: 1, IdempotencyKey: uuid.NewString()}).Value
	refs := readTargets(t, srv, owner, base+"/secrets/"+secretID+"/references")["items"].([]any)
	if len(refs) != 1 || refs[0].(map[string]any)["kind"] != "webhook" || refs[0].(map[string]any)["label"] != in.Name || refs[0].(map[string]any)["version"] != float64(1) {
		t.Fatal("missing webhook signing reference")
	}
	expect(t, deleteSecret(), 409)
	expect(t, call(t, srv.URL, "DELETE", plans+"/"+f.Plan, nil, owner, origin), 409)

	const body = `{"event":"promote"}`
	delivery := uuid.NewString()
	now := time.Now().Unix()
	send := func(id, eventID, raw, key string, timestamp int64, change func(*http.Request)) result {
		t.Helper()
		ts := strconv.FormatInt(timestamp, 10)
		mac := hmac.New(sha256.New, []byte(key))
		io.WriteString(mac, "pdr-plan-v1\n"+id+"\n"+eventID+"\n"+ts+"\n"+raw)
		req, e := http.NewRequest("POST", srv.URL+"/api/project-hooks/"+id+"/deliver", strings.NewReader(raw))
		if e != nil {
			t.Error(e)
			return result{}
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-NT-Delivery", eventID)
		req.Header.Set("X-NT-Timestamp", ts)
		req.Header.Set("X-NT-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		if change != nil {
			change(req)
		}
		r, e := srv.Client().Do(req)
		if e != nil {
			t.Error(e)
			return result{}
		}
		defer r.Body.Close()
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
		}
		return result{status: r.StatusCode, body: b}
	}
	deliver := func() result { return send(hook, delivery, body, secret, now, nil) }
	expect(t, send(hook, delivery, body, rotated, now, nil), 403)
	expect(t, send(hook, delivery, body, secret, now-301, nil), 403)
	expect(t, send(hook, delivery, body, secret, now+3600, nil), 403)
	expect(t, send(hook, delivery, body, secret, now, func(r *http.Request) { r.Header.Set("Origin", origin) }), 403)
	expect(t, send(hook, delivery, body, secret, now, func(r *http.Request) { r.AddCookie(owner) }), 403)
	expect(t, send(hook, delivery, body, secret, now, func(r *http.Request) { r.Header.Set("Authorization", "Bearer unrelated") }), 403)
	expect(t, send(hook, delivery, body, secret, now, func(r *http.Request) { r.Header.Add("X-NT-Timestamp", strconv.FormatInt(now, 10)) }), 403)
	expect(t, send(hook, delivery, body, secret, now, func(r *http.Request) { r.Header.Set("X-NT-Delivery", uuid.NewString()) }), 403)
	expect(t, send(hook, delivery, body, secret, now, func(r *http.Request) { r.URL.Path = "/api/project-hooks/" + uuid.NewString() + "/deliver" }), 403)
	expect(t, send(hook, delivery, `{"event":"promote","unitId":"other"}`, secret, now, nil), 422)
	expect(t, send(hook, delivery, `{"event":"promote","event":"promote"}`, secret, now, nil), 422)
	expect(t, send(hook, delivery, strings.Repeat("x", 1025), secret, now, nil), 413)
	expect(t, deliver(), 409) // no current successful source receipt yet
	// An ordinary project owner's hook is checked against live module,
	// project and asset grants on every delivery.
	grant := postID(t, srv, "/api/admin/grants", map[string]any{"userId": editorID, "resourceId": f.Asset}, owner)
	exec("UPDATE release_projects SET owner_id=$1 WHERE id=$2", editorID, f.Project)
	limitedInput := in
	limitedInput.Name = "受限所有者"
	limitedHook := postID(t, srv, hooks, limitedInput, editor)
	limitedDelivery := func() result { return send(limitedHook, delivery, body, secret, now, nil) }
	expect(t, limitedDelivery(), 409)
	exec("DELETE FROM role_permissions WHERE role_id=$1 AND action='project.manage'", role)
	expect(t, limitedDelivery(), 403)
	exec("INSERT INTO role_permissions(role_id,action) VALUES($1,'project.manage')", role)
	expect(t, call(t, srv.URL, "DELETE", "/api/admin/grants/"+grant, nil, owner, origin), 204)
	expect(t, limitedDelivery(), 403)
	postID(t, srv, "/api/admin/grants", map[string]any{"userId": editorID, "resourceId": f.Asset}, owner)
	exec("UPDATE release_projects SET owner_id=$1 WHERE id=$2", f.Actor, f.Project)
	expect(t, limitedDelivery(), 403)
	expect(t, call(t, srv.URL, "POST", hooks+"/"+limitedHook+"/disable", map[string]int{"version": 1}, owner, origin), 200)
	run := postID(t, srv, plans+"/"+f.Plan+"/file-runs", f.Input, owner)
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+run+"/start", map[string]any{}, owner, origin), 204)

	app.config.ProjectReleaseDisabled = true
	expect(t, deliver(), 403)
	app.config.ProjectReleaseDisabled = false
	resume, e := app.beginMaintenance(ctx)
	if e != nil {
		t.Fatal(e)
	}
	expect(t, deliver(), 503)
	resume()

	var wg sync.WaitGroup
	replies := make(chan result, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); replies <- deliver() }()
	}
	wg.Wait()
	close(replies)
	var plan string
	var replays int
	for r := range replies {
		expect(t, r, 200)
		response := object(t, r)
		id := response["planId"].(string)
		if plan != "" && plan != id {
			t.Fatal("duplicate drafts")
		}
		plan = id
		if response["replayed"] == true {
			replays++
		}
	}
	if replays != 1 {
		t.Fatal("expected one idempotent acknowledgement", replays)
	}
	expect(t, send(hook, delivery, " "+body, secret, now, nil), 409)
	expect(t, send(hook, uuid.NewString(), body, secret, now, nil), 409)
	draft := readTargets(t, srv, owner, plans+"/"+plan)
	if draft["status"] != "draft" || draft["promotionSourcePlanId"] != f.Plan || draft["releaseVersionId"] != source["releaseVersionId"] {
		t.Fatal("wrong draft or source")
	}
	fixture := planScheduleFixture{pool: pool, srv: srv, owner: owner, file: f, base: base}
	evidence := publisherEvidence{publisherConnection: publisherConnection{UnitID: dest, HookID: hook, DeliveryID: delivery}, PlanID: plan}
	fixture.publisherEvidence(t, &evidence, run, source["releaseVersionId"].(string), artifact["sha256"].(string))
	var events int

	exec("UPDATE users SET status='disabled' WHERE id=$1", f.Actor)
	expect(t, deliver(), 403)
	exec("UPDATE users SET status='enabled' WHERE id=$1", f.Actor)
	in.Name = "归档撤销"
	archivedHook := postID(t, srv, hooks, in, owner)
	exec("UPDATE release_projects SET archived=true WHERE id=$1", f.Project)
	expect(t, deliver(), 409)
	expect(t, call(t, srv.URL, "POST", hooks, in, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", hooks+"/"+archivedHook+"/disable", map[string]int{"version": 1}, owner, origin), 200)
	exec("UPDATE release_projects SET archived=false WHERE id=$1", f.Project)
	expect(t, send(archivedHook, uuid.NewString(), body, secret, now, nil), 403)
	expect(t, call(t, srv.URL, "DELETE", plans+"/"+plan, nil, owner, origin), 204)
	expect(t, deliver(), 409) // deleted draft leaves a consumed event, even with a new timestamp
	in.Name = "恢复检查"
	restoreHook := postID(t, srv, hooks, in, owner)
	// Changing the destination after registration cannot create a new draft.
	exec("UPDATE release_units SET version=version+1 WHERE id=$1", dest)
	expect(t, send(hook, uuid.NewString(), body, secret, now, nil), 409)
	disable := hooks + "/" + hook + "/disable"
	expect(t, call(t, srv.URL, "POST", disable, map[string]int{"version": 2}, owner, origin), 409)
	expect(t, call(t, srv.URL, "POST", disable, map[string]int{"version": 1}, editor, origin), 403)
	expect(t, call(t, srv.URL, "POST", disable, map[string]int{"version": 1}, owner, origin), 200)
	expect(t, deliver(), 403)
	expect(t, deleteSecret(), 409) // another enabled rule still uses this version
	if err := app.QuarantineRestoredState(ctx, "hook-restore", "control-plane"); err != nil {
		t.Fatal(err)
	}
	expect(t, send(restoreHook, uuid.NewString(), body, secret, now, nil), 403)
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM release_plan_hook_deliveries WHERE hook_id=$1 AND plan_id IS NULL", hook).Scan(&events); err != nil || events != 1 {
		t.Fatal(events, err)
	}
	// Fresh operator session: historical disabled rules release their secret refs.
	owner = loginAs(t, srv, "accept-admin")
	expect(t, deleteSecret(), 204)
	history := readTargets(t, srv, owner, hooks)
	for _, v := range history["items"].([]any) {
		row := v.(map[string]any)
		if row["enabled"] != false || row["secretId"] != "" || row["version"] != float64(2) {
			t.Fatal("unexpected disabled rule")
		}
	}
}
