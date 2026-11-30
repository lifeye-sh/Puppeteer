//go:build linux

package systemupdate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type queueTestInstallation struct {
	root  string
	state string
	file  string
	job   string
	plan  UpgradePlan
	keys  map[string]ed25519.PublicKey
}

func writeQueueFixture(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
}

func readQueueFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func newQueueTestInstallation(t *testing.T) queueTestInstallation {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("test uses a root-owned production-style installation")
	}
	tx, keys := transactionFixture(t)
	root := t.TempDir()
	state := filepath.Join(root, "config/upgrade-state")
	job := filepath.Join(state, tx.journal.Plan.ID)
	for _, dir := range []string{job, filepath.Join(root, "config/deployd-run")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"runner", "runner.sha256", "progress-token"} {
		writeQueueFixture(t, filepath.Join(job, name), []byte("private-fixture"))
	}
	compose := filepath.Join(root, "compose-managed.json")
	cfg, err := json.Marshal(map[string]any{"executor": map[string]any{"Directory": root, "Files": []string{compose}}})
	if err != nil {
		t.Fatal(err)
	}
	writeQueueFixture(t, filepath.Join(root, "config/deployd.json"), cfg)
	writeQueueFixture(t, compose, []byte("business configuration sentinel"))
	writeQueueFixture(t, filepath.Join(root, ".upgrade.lock"), nil)
	file := filepath.Join(state, "upgrade.json")
	writeQueueFixture(t, file, readQueueFixture(t, tx.path))
	writeQueueFixture(t, filepath.Join(state, "release-high-water.json"), readQueueFixture(t, filepath.Join(filepath.Dir(tx.path), "release-high-water.json")))
	return queueTestInstallation{root, state, file, job, tx.journal.Plan, keys}
}

func TestManualQueuedCancellationPreservesHistoryAndReleasesOldClients(t *testing.T) {
	f := newQueueTestInstallation(t)
	before := readQueueFixture(t, f.file)
	watermark := readQueueFixture(t, filepath.Join(f.state, "release-high-water.json"))
	v, err := manualUpgradeQueue(f.root, "", "", f.keys)
	if err != nil || v.Task != f.plan.ID || v.Stage != "queued" || !bytes.Equal(before, readQueueFixture(t, f.file)) {
		t.Fatalf("preview changed state or failed: %v %v", v, err)
	}
	v, err = manualUpgradeQueue(f.root, f.plan.ID, f.plan.Target, f.keys)
	if err != nil || v.Stage != "failed" || UpgradeBlocked(f.state) {
		t.Fatalf("original journal not terminal: %v %v", v, err)
	}
	tx, err := OpenTransaction(f.state, f.keys)
	if err != nil || len(tx.View().Events) != 2 || tx.View().Events[0].Stage != "queued" || tx.View().Events[1].Stage != "failed" || !strings.Contains(tx.View().Reason, "取消") || tx.View().PlanDigest != planDigest(f.plan) {
		t.Fatalf("unexpected persisted cancellation: %v", err)
	}
	driver := &upgradeFixture{}
	if err := tx.Run(context.Background(), driver); err != nil || len(driver.calls) != 0 {
		t.Fatalf("original runner changed deployment after cancellation: %v", err)
	}
	after := readQueueFixture(t, f.file)
	if _, err := manualUpgradeQueue(f.root, f.plan.ID, f.plan.Target, f.keys); err == nil || !bytes.Equal(after, readQueueFixture(t, f.file)) {
		t.Fatal("duplicate action changed terminal state")
	}
	if !bytes.Equal(watermark, readQueueFixture(t, filepath.Join(f.state, "release-high-water.json"))) ||
		string(readQueueFixture(t, filepath.Join(f.root, "compose-managed.json"))) != "business configuration sentinel" {
		t.Fatal("release watermark or business layout changed")
	}
	if _, err := os.Stat(filepath.Join(f.job, "progress-token")); err != nil {
		t.Fatal("original task artifacts removed")
	}
}

func TestManualQueuedCancellationRefusesUncertainTasks(t *testing.T) {
	for _, scenario := range []string{"locked", "wrong ID", "wrong target", "frozen", "intent", "archive", "tampered digest", "untrusted signature", "prior event", "preparing", "recovery_required", "automation", "wrong directory", "symlink journal", "writable job"} {
		t.Run(scenario, func(t *testing.T) {
			f := newQueueTestInstallation(t)
			task, target := f.plan.ID, f.plan.Target
			switch scenario {
			case "locked":
				unlock, err := LockTransaction(f.root)
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			case "wrong ID":
				task = strings.Repeat("1", 32)
			case "wrong target":
				target = f.plan.Source
			case "frozen":
				writeQueueFixture(t, filepath.Join(f.root, "config/deployd-run/upgrade-hold"), []byte(task))
			case "intent":
				writeQueueFixture(t, filepath.Join(f.job, "quiesce-intent"), []byte("1"))
			case "archive":
				writeQueueFixture(t, filepath.Join(f.state, task+".json"), []byte("archive"))
			case "untrusted signature":
				f.keys = nil
			case "wrong directory":
				writeQueueFixture(t, filepath.Join(f.root, "config/deployd.json"), []byte(`{"executor":{"Directory":"/somewhere-else"}}`))
			case "symlink journal":
				if err := os.Rename(f.file, f.file+".original"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(f.file+".original", f.file); err != nil {
					t.Fatal(err)
				}
			case "writable job":
				if err := os.Chmod(f.job, 0770); err != nil {
					t.Fatal(err)
				}
			default:
				tx, err := OpenTransaction(f.state, f.keys)
				if err != nil {
					t.Fatal(err)
				}
				j := tx.View()
				switch scenario {
				case "tampered digest":
					j.Plan.Actor = "changed"
				case "prior event":
					j.Events = append(j.Events, j.Events[0])
				case "automation":
					j.Plan.AutomationRevision = 2
					j.PlanDigest = planDigest(j.Plan)
				default:
					j.Stage = scenario
				}
				raw, err := json.Marshal(j)
				if err != nil {
					t.Fatal(err)
				}
				writeQueueFixture(t, f.file, raw)
			}
			before := readQueueFixture(t, f.file)
			if _, err := manualUpgradeQueue(f.root, task, target, f.keys); err == nil || (scenario == "locked" && !errors.Is(err, ErrUpgradeBusy)) {
				t.Fatalf("expected refusal for %s: %v", scenario, err)
			}
			if !bytes.Equal(before, readQueueFixture(t, f.file)) {
				t.Fatal("journal changed on refusal")
			}
		})
	}
}
