package application

import (
	"errors"
	"testing"

	"puppeteer/backend/internal/platform/fault"
)

// The process setting only revokes access. Exercise the public API, the
// worker's per-actor guard and the capability response for the same admin.
func TestProjectReleaseOperatorSuspension(t *testing.T) {
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	expect(t, call(t, srv.URL, "GET", "/api/projects", nil, owner, origin), 200)
	var actor string
	if err := pool.QueryRow(t.Context(), "SELECT id FROM users WHERE username='accept-admin'").Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if err := a.sourceActor(t.Context(), actor); err != nil {
		t.Fatal(err)
	}
	a.config.ProjectReleaseDisabled = true
	for _, method := range []string{"GET", "POST"} {
		expect(t, call(t, srv.URL, method, "/api/projects", nil, owner, origin), 403)
	}
	expect(t, call(t, srv.URL, "POST", "/api/projects/unused/sources/unused/builds", map[string]any{}, owner, origin), 403)
	if err := a.sourceActor(t.Context(), actor); !errors.Is(err, fault.Denied) {
		t.Fatal("background build guard", err)
	}
	caps := object(t, call(t, srv.URL, "GET", "/api/system/capabilities", nil, owner, origin))["features"].(map[string]any)
	for _, name := range []string{"projects.manage", "projects.sources", "projects.host-preparations", "projects.files-deploy", "projects.github-builds", "projects.plan-promotion", "projects.plan-webhooks", "projects.plan-schedules", "projects.plan-service-grants", "projects.task-results", "projects.task-schedules", "projects.local-task-export", "projects.rollouts", "projects.windows-installers", "projects.desktop-session", "projects.task-archives", "projects.iis-proxy", "projects.recovery"} {
		feature, ok := caps[name].(map[string]any)
		if !ok || feature["state"] != "unavailable" {
			t.Errorf("feature %s: %v", name, feature)
		}
	}
	if caps["projects.deploy"].(map[string]any)["state"] != "not_implemented" {
		t.Fatal("unimplemented generic deploy capability changed")
	}
	expect(t, call(t, srv.URL, "GET", "/api/account/info", nil, owner, origin), 200)
}
