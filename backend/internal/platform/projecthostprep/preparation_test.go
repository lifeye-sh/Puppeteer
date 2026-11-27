package projecthostprep

import (
	"github.com/google/uuid"
	"strings"
	"testing"
)

func TestHostPreparationBootEvidence(t *testing.T) {
	for _, tc := range []struct {
		state, boot, marker, want string
		has                       bool
	}{
		{"ready", "boot1", "boot1", "waiting_restart", true},
		{"ready", "boot2", "boot1", "ready", true},
		{"missing", "boot2", "boot1", "unknown", true},
		{"waiting_restart", "boot2", "boot1", "waiting_restart", true},
		{"ready", "boot2", "", "ready", false},
		{"ready", "boot1", "", "", true},
	} {
		got, e := observedAfterClaim(tc.state, "boot1", tc.boot, []byte(tc.marker), tc.has)
		if got != tc.want || (e != nil) != (tc.want == "") {
			t.Fatal(tc, got, e)
		}
	}
}
func TestHostPreparationLocalSourceContract(t *testing.T) {
	s := Scope{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), Kind: "windows-feature", Package: "IIS-WebServerRole"}
	if !s.Valid("windows") || s.Valid("linux") {
		t.Fatal(s)
	}
	s.Package = "TelnetClient"
	if s.Valid("windows") {
		t.Fatal("unexpected unmanaged feature")
	}
	s.Kind = "debian-runtime"
	s.Package = "nodejs"
	s.Version = "22.1.0+deb12"
	s.SHA256 = strings.Repeat("a", 64)
	if !s.Valid("linux") || s.Valid("windows") {
		t.Fatal("platform")
	}
	s.Package = "curl"
	if s.Valid("linux") {
		t.Fatal("unlisted package")
	}
	s.Kind = "windows-runtime-msi"
	s.Package = "nodejs"
	s.ProductCode = "{D9A4831F-C381-47C0-ADE3-5386626E653C}"
	if !s.Valid("windows") {
		t.Fatal("fixed MSI")
	}
	s.ProductCode = ""
	if s.Valid("windows") {
		t.Fatal("missing MSI identity")
	}
}
