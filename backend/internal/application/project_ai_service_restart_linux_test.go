//go:build linux

package application

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Exercise the normal model, grant, dispatch and receipt APIs against the service
// which the Agent just restored after the new version failed its health check.
func assertNativeRepairRestart(t *testing.T, srv *httptest.Server, pool *pgxpool.Pool, owner *http.Cookie, base, planID, unitID, runID, snapshot, startsFile string) {
	t.Helper()
	caseID := uuid.NewString()
	decision, err := json.Marshal(repairDecision{CaseID: caseID, Action: "restart_service", Reason: "service_health"})
	if err != nil {
		t.Fatal(err)
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(decision)}}}})
	}))
	defer model.Close()
	profile := postID(t, srv, "/api/admin/ai/profiles", map[string]any{"name": "restart-model", "baseUrl": model.URL, "model": "fixture", "allowPrivate": true, "enabled": true, "maxOutputTokens": 256}, owner)
	expect(t, call(t, srv.URL, "PUT", "/api/admin/ai/settings", map[string]any{"enabled": true, "readonlyEnabled": true, "version": 1}, owner, origin), 200)
	collection := base + "/plans/" + planID + "/ai-repairs"
	in := repairGrant{ID: caseID, Source: runID, Allowed: "restart_service", Snapshot: snapshot}
	expect(t, call(t, srv.URL, "POST", collection, in, owner, origin), 204)
	readCase := func() repairCase {
		t.Helper()
		response := call(t, srv.URL, "GET", collection, nil, owner, origin)
		expect(t, response, 200)
		var data struct{ Items []repairCase }
		decodeTest(t, response.body, &data)
		for _, item := range data.Items {
			if item.ID == caseID {
				return item
			}
		}
		t.Fatalf("missing repair %s", caseID)
		return repairCase{}
	}
	granted := readCase()
	if granted.Source.State != "failed" || granted.Source.Reason != "health_failed_rolled_back" {
		t.Fatalf("expected the failed deployment with a retained service, got %+v", granted.Source)
	}
	conversation := postID(t, srv, "/api/ai/conversations", map[string]any{"profileId": profile, "title": "Test restart", "contextType": "project-unit", "contextId": unitID}, owner)
	preview := call(t, srv.URL, "GET", "/api/ai/context?type=project-unit&targetId="+unitID, nil, owner, origin)
	expect(t, preview, 200)
	message := call(t, srv.URL, "POST", "/api/ai/conversations/"+conversation+"/messages", map[string]any{"text": granted.Prompt, "contextDigest": object(t, preview)["digest"], "clientMessageId": uuid.NewString()}, owner, origin)
	expect(t, message, 200)
	if object(t, message)["state"] != "succeeded" {
		t.Fatal(string(message.body))
	}
	path := collection + "/" + caseID
	empty := map[string]any{}
	expect(t, call(t, srv.URL, "POST", path+"/analyze", empty, owner, origin), 204)
	starts := func() int {
		t.Helper()
		raw, err := os.ReadFile(startsFile)
		if err != nil {
			t.Fatal(err)
		}
		count, err := strconv.Atoi(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		return count
	}
	before := starts()
	expect(t, call(t, srv.URL, "POST", path+"/execute", empty, owner, origin), 204)
	if count := starts(); count != before+1 {
		t.Fatalf("authorized restart changed native service starts from %d to %d", before, count)
	}
	receipt := readCase()
	if receipt.State != "dispatched" || receipt.Outcome != "succeeded" || receipt.Operation == "" || receipt.Decision == nil || receipt.Decision.Action != in.Allowed {
		t.Fatalf("missing successful restart receipt: %+v", receipt)
	}
	for range 2 {
		expect(t, call(t, srv.URL, "POST", path+"/execute", empty, owner, origin), 204)
	}
	if count := starts(); count != before+1 || readCase().Operation != receipt.Operation {
		t.Fatalf("duplicate dispatch after native restart: before %d, now %d", before, count)
	}
	var operations int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM release_service_operations WHERE source_run_id=$1 AND idempotency_key=$2", runID, caseID).Scan(&operations); err != nil || operations != 1 {
		t.Fatal("expected one durable operation", operations, err)
	}
	t.Logf("authorized restart changed service starts from %d to %d; two retries reused the same operation", before, before+1)
}
