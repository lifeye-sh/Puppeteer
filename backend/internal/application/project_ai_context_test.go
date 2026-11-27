package application

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/modules/projectrelease"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProjectAIContextConsentRedactionAndRevocation(t *testing.T) {
	pool, _, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	p, u := targetFixture(t, srv, owner, "ai-draft")
	role := postID(t, srv, "/api/admin/roles", map[string]any{"name": "draft-author", "permissions": []string{"project.manage"}}, owner)
	editorID := postID(t, srv, "/api/admin/users", userInput("draft-author", []string{role}, nil), owner)
	editor := loginAs(t, srv, "draft-author")
	addProjectMember(t, srv, owner, p, "draft-author", "maintainer")
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		raw, _ := json.Marshal(body)
		for _, secret := range []string{"CONFIG_PRIVATE_MARKER", "ARGUMENT_PRIVATE_MARKER", "/usr/bin/node", p, u} {
			if strings.Contains(string(raw), secret) {
				t.Error("context leaked non-allowlisted data")
			}
		}
		if !strings.Contains(string(raw), "systemd") || !strings.Contains(string(raw), "reviewable deployment") {
			t.Error("project advisory context missing")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"部署草稿：待核对运行时版本及账号。"}}]}`))
	}))
	defer model.Close()
	profile := postID(t, srv, "/api/admin/ai/profiles", map[string]any{"name": "draft-model", "baseUrl": model.URL, "model": "fixture", "allowPrivate": true, "enabled": true, "maxOutputTokens": 64}, owner)
	previewPath := "/api/ai/context?type=project-unit&targetId=" + u
	expect(t, call(t, srv.URL, "GET", previewPath, nil, editor, origin), 403)
	expect(t, call(t, srv.URL, "PUT", "/api/admin/ai/settings", map[string]any{"enabled": true, "readonlyEnabled": true, "version": 1}, owner, origin), 200)
	preview := call(t, srv.URL, "GET", previewPath, nil, editor, origin)
	expect(t, preview, 200)
	oldDigest := object(t, preview)["digest"]
	config := processDefinition("linux")
	config.Process.Arguments = []string{"ARGUMENT_PRIVATE_MARKER"}
	expect(t, call(t, srv.URL, "PUT", "/api/projects/"+p+"/units/"+u+"/runtime", projectrelease.RuntimeInput{Version: 1, Config: config}, owner, origin), 204)
	convo := postID(t, srv, "/api/ai/conversations", map[string]any{"profileId": profile, "title": "发布草稿", "contextType": "project-unit", "contextId": u}, editor)
	path := "/api/ai/conversations/" + convo
	msg := map[string]any{"text": "生成部署与准备草稿", "clientMessageId": "a401f918-799c-45f8-a3b3-74c0548a390a"}
	expect(t, call(t, srv.URL, "POST", path+"/messages", msg, editor, origin), 409)
	msg["contextDigest"] = oldDigest
	expect(t, call(t, srv.URL, "POST", path+"/messages", msg, editor, origin), 409)
	if calls.Load() != 0 {
		t.Fatal("unconfirmed metadata sent")
	}
	preview = call(t, srv.URL, "GET", previewPath, nil, editor, origin)
	expect(t, preview, 200)
	msg["contextDigest"] = object(t, preview)["digest"]
	// A rejected context audit must prevent any external model request.
	_, err := pool.Exec(context.Background(), `CREATE FUNCTION reject_draft_context() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='ai.context_read' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_draft_context BEFORE INSERT ON operation_logs FOR EACH ROW EXECUTE FUNCTION reject_draft_context();`)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, srv.URL, "POST", path+"/messages", msg, editor, origin), 503)
	if calls.Load() != 0 {
		t.Fatal("audit failure sent model request")
	}
	if _, err = pool.Exec(context.Background(), "DROP TRIGGER reject_draft_context ON operation_logs"); err != nil {
		t.Fatal(err)
	}
	r := call(t, srv.URL, "POST", path+"/messages", msg, editor, origin)
	expect(t, r, 200)
	if object(t, r)["state"] != "succeeded" {
		t.Fatal(string(r.body))
	}
	expect(t, call(t, srv.URL, "POST", path+"/messages", msg, editor, origin), 200)
	if calls.Load() != 1 {
		t.Fatal("duplicate generation", calls.Load())
	}
	tools := call(t, srv.URL, "GET", path+"/tools", nil, editor, origin)
	expect(t, tools, 200)
	var listing []any
	decodeTest(t, tools.body, &listing)
	if len(listing) != 0 {
		t.Fatal("unexpected tool executions")
	}
	for _, name := range []string{"asset_inspect", "system_update_status"} {
		expect(t, call(t, srv.URL, "POST", path+"/tools", map[string]any{"clientId": "b401f918-799c-45f8-a3b3-74c0548a390a", "name": name, "arguments": map[string]any{}}, editor, origin), 403)
	}
	expect(t, call(t, srv.URL, "PUT", "/api/projects/"+p+"/members/"+editorID, map[string]any{"role": "viewer", "version": memberVersion(t, srv, owner, p)}, owner, origin), 200)
	expect(t, call(t, srv.URL, "GET", previewPath, nil, editor, origin), 403)
	expect(t, call(t, srv.URL, "GET", path, nil, editor, origin), 403)
	expect(t, call(t, srv.URL, "POST", path+"/messages", msg, editor, origin), 403)
	if calls.Load() != 1 {
		t.Fatal("revoked member reached model")
	}
}
