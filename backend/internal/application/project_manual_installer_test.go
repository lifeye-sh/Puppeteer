package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInstallerNativeManualHandoffContract(t *testing.T) {
	read := func(t *testing.T, name string) installerJournal {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("testdata", "installer-journals", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var journal installerJournal
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&journal); err != nil {
			t.Fatal(name, err)
		}
		if err := journal.validate(journal.UpdatedAt); err != nil {
			t.Fatal(name, err)
		}
		return journal
	}
	for _, c := range []struct{ action, suffix, terminal string }{
		{"install", "verified", "manual_verified"},
		{"upgrade", "cancelled", "manual_cancelled"},
		{"uninstall", "verified", "manual_verified"},
		{"uninstall", "cancelled", "manual_cancelled"},
	} {
		t.Run(c.action+"/"+c.suffix, func(t *testing.T) {
			open := read(t, "manual-"+c.action+"-required")
			final := read(t, "manual-"+c.action+"-"+c.suffix)
			if open.Action != c.action || final.Action != c.action || open.State != "manual_required" || final.State != c.terminal ||
				open.PlanID != final.PlanID || open.AssetID != final.AssetID || open.Artifact != final.Artifact ||
				open.Definition != final.Definition || open.Snapshot != final.Snapshot || open.Product != final.Product || open.Scope != final.Scope {
				t.Fatalf("unexpected %s fixture binding", c.action)
			}
			if changed, err := journalTransition(open, final); err != nil || !changed {
				t.Fatal("native revision refused", err)
			}
			if changed, err := journalTransition(final, final); err != nil || changed {
				t.Fatal("native revision replay", err)
			}
		})
	}
}

func testManualInstallerHandoff(t *testing.T, pool *pgxpool.Pool, server *httptest.Server, owner *http.Cookie, exportURL, checksURL string) {
	t.Helper()
	export := call(t, server.URL, "GET", exportURL, nil, owner, origin)
	expect(t, export, 200)
	var def windowsInstallerDefinition
	if err := json.Unmarshal(export.body, &def); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(export.body)
	policy := sha256.Sum256([]byte("manual fixture policy"))
	pending := installerJournal{
		PlanID: def.PlanID, AssetID: def.AssetID, Snapshot: def.SnapshotSHA256,
		Definition: hex.EncodeToString(digest[:]), Policy: hex.EncodeToString(policy[:]), Artifact: def.ArtifactSHA256,
		Product: "manual-fixture", Scope: "user", Action: "install", Expected: "2.0",
		Boot: "638900000000000000", State: "manual_required", UpdatedAt: time.Now().UTC(),
	}
	post := func(j any, want int) map[string]any {
		t.Helper()
		result := call(t, server.URL, "POST", checksURL, j, owner, origin)
		expect(t, result, want)
		if want == 200 {
			return object(t, result)
		}
		return nil
	}
	withoutDetected := func(j installerJournal) map[string]json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		delete(fields, "detectedVersion")
		return fields
	}
	target := "2.0.0.0"
	confirmed := pending
	confirmed.State, confirmed.Detected, confirmed.UpdatedAt = "manual_verified", &target, pending.UpdatedAt.Add(time.Second)
	post(confirmed, 409)
	expect(t, call(t, server.URL, "POST", checksURL, pending, nil, origin), 401)
	first := post(pending, 200)
	post(withoutDetected(pending), 200) // Legacy installation journal.
	if first["source"] != "operator_import" || first["version"] != float64(1) || post(pending, 200)["version"] != float64(1) {
		t.Fatal("expected an idempotent operator handoff", first)
	}
	automatic := pending
	automatic.State, automatic.UpdatedAt = "running", confirmed.UpdatedAt
	post(automatic, 409)
	fabricated := confirmed
	exit := int32(0)
	fabricated.ExitCode = &exit
	post(fabricated, 422)
	wrongVersion := "1.0"
	fabricated = confirmed
	fabricated.Detected = &wrongVersion
	post(fabricated, 422)
	last := post(confirmed, 200)
	if last["id"] != first["id"] || last["version"] != float64(2) || post(confirmed, 200)["version"] != float64(2) {
		t.Fatal("version confirmation must revise the original observation exactly once", last)
	}

	upgrade := pending
	upgrade.Action, upgrade.Previous, upgrade.Detected = "upgrade", &wrongVersion, &wrongVersion
	cancelled := upgrade
	cancelled.State, cancelled.UpdatedAt = "manual_cancelled", confirmed.UpdatedAt
	post(cancelled, 409)
	start := post(upgrade, 200)
	cancel := post(cancelled, 200)
	if start["id"] != cancel["id"] || cancel["version"] != float64(2) || post(cancelled, 200)["version"] != float64(2) {
		t.Fatal("cancellation must close the existing upgrade observation", cancel)
	}
	late := confirmed
	late.Action, late.Previous, late.UpdatedAt = "upgrade", &wrongVersion, cancelled.UpdatedAt.Add(time.Second)
	post(late, 409)

	removal := pending
	removal.Action, removal.Previous, removal.Detected = "uninstall", &target, &target
	removed := removal
	removed.State, removed.Detected, removed.UpdatedAt = "manual_verified", nil, confirmed.UpdatedAt
	post(removed, 422) // No explicit absence evidence.
	removed.AbsenceConfirmed = true
	post(removed, 409) // No registered handoff.
	removalStart := post(removal, 200)
	post(withoutDetected(removed), 422)
	invalid := removed
	invalid.Detected = &wrongVersion
	post(invalid, 422)
	invalid.Detected = &target
	post(invalid, 422)
	invalid = removed
	invalid.Previous = &wrongVersion
	post(invalid, 422)
	invalid = confirmed
	invalid.AbsenceConfirmed = true
	post(invalid, 422)
	secondRemoval := removal
	secondRemoval.Product = "cancel-fixture"
	secondStart := post(secondRemoval, 200)
	if _, err := pool.Exec(context.Background(), `UPDATE release_installer_definitions SET expires_at=clock_timestamp()-interval '1 second' WHERE digest=$1`, removal.Definition); err != nil {
		t.Fatal(err)
	}
	unregistered := removal
	unregistered.Product = "late-fixture"
	post(unregistered, 409)
	end := post(removed, 200)
	if end["id"] != removalStart["id"] || end["version"] != float64(2) || post(removed, 200)["version"] != float64(2) {
		t.Fatal("verified uninstall must update the original observation exactly once", end)
	}
	post(removal, 409)
	cancelRemoval := secondRemoval
	cancelRemoval.State, cancelRemoval.UpdatedAt = "manual_cancelled", confirmed.UpdatedAt
	if last := post(cancelRemoval, 200); last["id"] != secondStart["id"] || last["version"] != float64(2) || post(cancelRemoval, 200)["version"] != float64(2) {
		t.Fatal("cancelling the registered removal must be idempotent", last)
	}
	late = removed
	late.Product, late.UpdatedAt = secondRemoval.Product, cancelRemoval.UpdatedAt.Add(time.Second)
	post(late, 409)
	list := readTargets(t, server, owner, checksURL)
	states := map[any]string{}
	for _, item := range list["items"].([]any) {
		record := item.(map[string]any)
		if record["id"] == first["id"] || record["id"] == start["id"] || record["id"] == removalStart["id"] || record["id"] == secondStart["id"] {
			journal := record["journal"].(map[string]any)
			if record["source"] != "operator_import" || record["version"] != float64(2) || journal["exitCode"] != nil {
				t.Fatal("unexpected manual observation provenance", record)
			}
			states[record["id"]] = journal["state"].(string)
			if record["id"] == removalStart["id"] && (journal["absenceConfirmed"] != true || journal["detectedVersion"] != nil) {
				t.Fatal("uninstall history lost its absence observation", journal)
			}
		}
	}
	if list["supportsManualHandoff"] != true || list["supportsManualUninstall"] != true || states[first["id"]] != "manual_verified" || states[start["id"]] != "manual_cancelled" {
		t.Fatal("expected supported handoff and both terminal observations", list)
	}
	if states[removalStart["id"]] != "manual_verified" || states[secondStart["id"]] != "manual_cancelled" {
		t.Fatal("expected both uninstall outcomes in history", list)
	}
}
