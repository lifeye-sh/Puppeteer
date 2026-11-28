//go:build linux

package application

import (
	"context"
	"encoding/pem"
	"github.com/google/uuid"
	"io"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/modules/notification"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProjectReleaseNotificationTransactionAndEligibility(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	f := fileRunFixture(t, a, srv, owner, "notification-files")
	ctx := context.Background()
	var sent atomic.Int64
	vendor := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/cgi-bin/gettoken" {
			_, _ = w.Write([]byte(`{"access_token":"fixture-token"}`))
			return
		}
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 8192))
		if strings.Contains(string(raw), f.Directory) || strings.Contains(string(raw), f.Asset) {
			t.Error("notification contains private deployment data")
		}
		sent.Add(1)
		_, _ = w.Write([]byte(`{"errcode":0}`))
	}))
	defer vendor.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: vendor.TLS.Certificates[0].Certificate[0]}))
	channel := postID(t, srv, "/api/admin/notifications/channels", notification.Channel{Name: "release fixture", Type: "wecom", Enabled: true, Secret: "fixture-only", Config: notification.Config{APIBase: vendor.URL, CorpID: "fixture", AgentID: 1, CA: ca}}, owner)
	postID(t, srv, "/api/admin/notifications/bindings", notification.Binding{UserID: f.Actor, ChannelID: channel, Address: "owner", Enabled: true}, owner)
	rule := notification.Rule{Name: "release outcomes", Enabled: true, Events: []string{"project.release.succeeded", "project.release.failed", "project.release.unknown", "project.release.cancelled"}, ChannelIDs: []string{channel}, Mode: "requester"}
	ruleID := postID(t, srv, "/api/admin/notifications/rules", rule, owner)
	rule.Mode = "reviewers"
	expect(t, call(t, srv.URL, "POST", "/api/admin/notifications/rules", rule, owner, origin), 422)
	base := "/api/projects/" + f.Project
	create := func() string {
		t.Helper()
		f.Input.IdempotencyKey = uuid.NewString()
		r := call(t, srv.URL, "POST", base+"/plans/"+f.Plan+"/file-runs", f.Input, owner, origin)
		expect(t, r, 200)
		return object(t, r)["id"].(string)
	}
	id := create()
	if _, e := pool.Exec(ctx, `CREATE FUNCTION reject_project_notification() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.event_type LIKE 'project.release.%' THEN RAISE EXCEPTION 'fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_project_notification BEFORE INSERT ON notification_events FOR EACH ROW EXECUTE FUNCTION reject_project_notification();`); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/cancel", map[string]any{}, owner, origin), 503)
	var state string
	if e := pool.QueryRow(ctx, "SELECT state FROM release_file_runs WHERE id=$1", id).Scan(&state); e != nil || state != "queued" {
		t.Fatal("notification failure committed transition", state, e)
	}
	if _, e := pool.Exec(ctx, "DROP TRIGGER reject_project_notification ON notification_events"); e != nil {
		t.Fatal(e)
	}
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/cancel", map[string]any{}, owner, origin), 204)
	for i := 0; i < 2; i++ {
		if e := a.db.Within(ctx, func(c context.Context) error {
			return a.enqueueProjectRelease(c, "files", f.Project, id, "queued", "cancelled")
		}); e != nil {
			t.Fatal(e)
		}
	}
	var count int
	if e := pool.QueryRow(ctx, "SELECT count(*) FROM notification_events WHERE project_file_run_id=$1", id).Scan(&count); e != nil || count != 1 {
		t.Fatal("outbox dedup", count, e)
	}
	service := a.notifications()
	if e := service.Expand(ctx); e != nil {
		t.Fatal(e)
	}
	if e := service.DeliverOne(ctx, a.notificationEligible); e != nil {
		t.Fatal(e)
	}
	if sent.Load() != 1 {
		t.Fatal("eligible owner not notified")
	}
	// Current event selection must still match after expansion.
	id = create()
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/cancel", map[string]any{}, owner, origin), 204)
	if e := service.Expand(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, "UPDATE notification_rules SET events=ARRAY['project.release.failed'] WHERE id=$1", ruleID); e != nil {
		t.Fatal(e)
	}
	if e := service.DeliverOne(ctx, a.notificationEligible); e != nil {
		t.Fatal(e)
	}
	if sent.Load() != 1 {
		t.Fatal("removed event still delivered")
	}
	if _, e := pool.Exec(ctx, "UPDATE notification_rules SET events=ARRAY['project.release.cancelled'] WHERE id=$1", ruleID); e != nil {
		t.Fatal(e)
	}

	// An expanded delivery cannot outlive channel or recipient removal.
	for _, change := range []string{"channel", "recipient"} {
		id = create()
		expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/cancel", map[string]any{}, owner, origin), 204)
		if e := service.Expand(ctx); e != nil {
			t.Fatal(e)
		}
		if change == "channel" {
			if _, e := pool.Exec(ctx, "UPDATE notification_rules SET channel_ids=ARRAY[$2::uuid] WHERE id=$1", ruleID, uuid.NewString()); e != nil {
				t.Fatal(e)
			}
		} else {
			if _, e := pool.Exec(ctx, "UPDATE notification_rules SET recipient_mode='specified',recipient_ids=ARRAY[$2::uuid] WHERE id=$1", ruleID, uuid.NewString()); e != nil {
				t.Fatal(e)
			}
		}
		if e := service.DeliverOne(ctx, a.notificationEligible); e != nil {
			t.Fatal(e)
		}
		if sent.Load() != 1 {
			t.Fatal("removed channel or recipient still delivered", change)
		}
		if _, e := pool.Exec(ctx, "UPDATE notification_rules SET channel_ids=ARRAY[$2::uuid],recipient_mode='requester',recipient_ids='{}' WHERE id=$1", ruleID, channel); e != nil {
			t.Fatal(e)
		}
	}
	// Revocation after enqueue prevents sending even to the original requester.
	id = create()
	expect(t, call(t, srv.URL, "POST", base+"/file-runs/"+id+"/cancel", map[string]any{}, owner, origin), 204)
	if e := service.Expand(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, "UPDATE release_projects SET archived=true WHERE id=$1", f.Project); e != nil {
		t.Fatal(e)
	}
	if e := service.DeliverOne(ctx, a.notificationEligible); e != nil {
		t.Fatal(e)
	}
	if sent.Load() != 1 {
		t.Fatal("archived project notification delivered")
	}
	if _, e := pool.Exec(ctx, "UPDATE release_projects SET archived=false WHERE id=$1", f.Project); e != nil {
		t.Fatal(e)
	}
	// Restore must neither enqueue new cancellation mail nor replay old outbox.
	id = create()
	if e := a.db.Within(ctx, func(c context.Context) error {
		if e := service.QuarantineRestore(c); e != nil {
			return e
		}
		return a.projectFileStore("", "fixture").QuarantineRestore(c)
	}); e != nil {
		t.Fatal(e)
	}
	if e := pool.QueryRow(ctx, "SELECT count(*) FROM notification_events WHERE project_file_run_id=$1", id).Scan(&count); e != nil || count != 0 {
		t.Fatal("restore generated notification", count, e)
	}
}
