package projectrelease

import "testing"

func TestBasicTargetChecksNeverInferPlatformOrReadiness(t *testing.T) {
	for _, os := range []string{"linux", "windows"} {
		for _, protocol := range []string{"ssh", "rdp", "vnc", "telnet"} {
			checks := BasicTargetChecks(Unit{UnitInput: UnitInput{TargetOS: os}}, protocol, true, false)
			values := map[string]string{}
			for _, c := range checks {
				values[c.Code] = c.Status
			}
			if values["platform"] != "unknown" || values["runtime"] != "unknown" || values["executor"] != "blocked" {
				t.Fatal(os, protocol, checks)
			}
			if protocol == "telnet" && values["transport"] != "blocked" {
				t.Fatal(checks)
			}
		}
	}
	checks := BasicTargetChecks(Unit{}, "", false, true)
	for _, c := range checks {
		if (c.Code == "access" || c.Code == "project") && c.Status != "blocked" {
			t.Fatal(checks)
		}
	}
}
