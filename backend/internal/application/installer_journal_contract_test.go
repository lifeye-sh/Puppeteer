package application

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The files are byte-for-byte PowerShell journals from the native executable
// and maintenance-reboot fixture, including .NET timestamps and hash casing.
func TestInstallerNativeJournalContract(t *testing.T) {
	read := func(name string) installerJournal {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("testdata", "installer-journals", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var j installerJournal
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&j); err != nil {
			t.Fatal(name, err)
		}
		if err = j.validate(j.UpdatedAt); err != nil {
			t.Fatal(name, err)
		}
		return j
	}
	native := read("actual-native-reboot-pending")
	if native.State != "reboot_pending" || native.RebootRequestedAt != nil {
		t.Fatal("unexpected initial receipt")
	}
	pending := read("maintenance-checkpoint")
	final := read("confirmed-after-boot")
	if pending.RebootRequestedAt == nil || !journalSameDate(pending.RebootRequestedAt, final.RebootRequestedAt) || final.State != "succeeded" || pending.Definition != final.Definition || pending.PlanID != final.PlanID || pending.AssetID != final.AssetID {
		t.Fatal("maintenance receipt binding")
	}
	if changed, err := journalTransition(pending, final); !changed || err != nil {
		t.Fatal("reconciled update rejected", err)
	}
	if changed, err := journalTransition(final, final); changed || err != nil {
		t.Fatal("duplicate receipt", err)
	}
}

func TestInstallerManualJournalValidation(t *testing.T) {
	now := time.Now().UTC()
	digest := strings.Repeat("a", 64)
	base := installerJournal{
		PlanID: "4cd95dda-44e8-4921-951d-1d29f4419683", AssetID: "facc9049-be2f-4138-9732-59b99e5f0120",
		Snapshot: digest, Definition: digest, Policy: digest, Artifact: digest, Product: "fixture",
		Scope: "machine", Boot: "638900000000000000", Expected: "2.10", UpdatedAt: now,
	}
	for _, tc := range []struct {
		state, action, previous, detected string
		valid                             bool
	}{
		{"manual_required", "install", "", "", true},
		{"manual_verified", "install", "", "2.10.0.0", true},
		{"manual_cancelled", "install", "", "", true},
		{"manual_required", "upgrade", "2.9.99", "2.9.99", true},
		{"manual_verified", "upgrade", "2.9.99", "2.10.0.0", true},
		{"manual_cancelled", "upgrade", "2.9.99", "2.9.99", true},
		{"manual_required", "uninstall", "2.10.0", "2.10.0", true},
		{"manual_cancelled", "uninstall", "2.10.0", "2.10.0", true},
		{"manual_required", "uninstall", "1.0", "1.0", false},
		{"manual_required", "uninstall", "2.10", "", false},
		{"manual_cancelled", "uninstall", "2.10", "1.0", false},
		{"manual_verified", "uninstall", "2.10", "", false}, // Missing explicit absence confirmation.
		{"manual_required", "repair", "", "", false},
		{"manual_verified", "uninstall", "", "", false},
		{"manual_cancelled", "downgrade", "2.11", "2.11", false},
		{"manual_required", "install", "2.0", "2.0", false},
		{"manual_required", "upgrade", "", "", false},
		{"manual_verified", "upgrade", "2.10.0", "2.10", false},
		{"manual_required", "upgrade", "2.11", "2.11", false},
		{"manual_required", "upgrade", "2.9", "2.10", false},
		{"manual_verified", "install", "", "", false},
		{"manual_verified", "upgrade", "2.9", "2.9.1", false},
		{"manual_cancelled", "upgrade", "2.9", "2.10", false},
	} {
		j := base
		j.Action, j.State = tc.action, tc.state
		if tc.previous != "" {
			j.Previous = &tc.previous
		}
		if tc.detected != "" {
			j.Detected = &tc.detected
		}
		if err := j.validate(now); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
		if tc.valid {
			code := int32(0)
			j.ExitCode = &code
			if err := j.validate(now); err == nil {
				t.Errorf("%+v accepted an installer exit code", tc)
			}
			j.ExitCode, j.RebootRequestedAt = nil, &now
			if err := j.validate(now); err == nil {
				t.Errorf("%+v accepted a reboot request", tc)
			}
		}
	}
}

func TestInstallerManualJournalTransition(t *testing.T) {
	older, target := "1.0.0.0", "2.0.0.0"
	required := installerJournal{State: "manual_required", Action: "upgrade", Previous: &older, Detected: &older, Expected: target, UpdatedAt: time.Now().UTC()}
	verified := required
	verified.State, verified.Detected, verified.UpdatedAt = "manual_verified", &target, required.UpdatedAt.Add(time.Second)
	cancelled := required
	cancelled.State, cancelled.UpdatedAt = "manual_cancelled", verified.UpdatedAt
	for _, terminal := range []installerJournal{verified, cancelled} {
		if changed, err := journalTransition(required, terminal); !changed || err != nil {
			t.Errorf("rejected %s: %v", terminal.State, err)
		}
		if changed, err := journalTransition(terminal, terminal); changed || err != nil {
			t.Errorf("duplicate %s: %v", terminal.State, err)
		}
		stale := terminal
		stale.UpdatedAt = required.UpdatedAt
		if _, err := journalTransition(required, stale); err == nil {
			t.Errorf("accepted non-advancing %s", terminal.State)
		}
	}
	for _, manual := range []installerJournal{required, verified, cancelled} {
		for _, auto := range []string{"running", "verifying", "reboot_pending", "succeeded"} {
			before, after := manual, manual
			before.State, before.UpdatedAt = auto, manual.UpdatedAt.Add(-time.Second)
			after.State, after.UpdatedAt = auto, manual.UpdatedAt.Add(time.Second)
			if _, err := journalTransition(before, manual); err == nil {
				t.Errorf("accepted %s -> %s", auto, manual.State)
			}
			if _, err := journalTransition(manual, after); err == nil {
				t.Errorf("accepted %s -> %s", manual.State, auto)
			}
		}
	}
	cancelled.UpdatedAt = verified.UpdatedAt.Add(time.Second)
	if _, err := journalTransition(verified, cancelled); err == nil {
		t.Error("accepted cancellation after verification")
	}
	verified.UpdatedAt = cancelled.UpdatedAt.Add(time.Second)
	if _, err := journalTransition(cancelled, verified); err == nil {
		t.Error("accepted verification after cancellation")
	}
}
