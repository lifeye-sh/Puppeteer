package projectiis

import (
	"errors"
	"strings"
	"testing"
)

func TestProxyPrerequisitesByAction(t *testing.T) {
	for _, tc := range []struct {
		action string
		native string
		check  bool
	}{
		{"inspect", "inspect", false}, {"stop", "stop", false},
		{"apply", "apply", true}, {"start", "start", true},
		{"inspect-for-activation", "inspect", true}, {"stop-for-activation", "stop", true},
	} {
		for _, port := range []int{0, 18081} {
			site := fixture()
			site.UpstreamPort = port
			q, err := prepare(tc.action, site, nil)
			if err != nil || q.Action != tc.native || q.RequireProxy != (tc.check && port != 0) {
				t.Fatalf("action=%s port=%d native=%s guard=%t err=%v", tc.action, port, q.Action, q.RequireProxy, err)
			}
		}
	}
}

func TestPreserveIISCertificateBindings(t *testing.T) {
	old := fixture()
	old.Bindings = []Binding{{Protocol: "https", IPAddress: "*", Port: 443, Hostname: "app.example.com", CertificateThumbprint: strings.Repeat("A", 40), SNI: true}}
	next := old
	next.PhysicalPath = `D:\网站\release-v2`
	q, err := prepare("apply", next, &old)
	if err != nil || !q.PreserveBindings {
		t.Fatal(q, err)
	}
	for _, action := range []string{"inspect", "start", "stop"} {
		if _, err := prepare(action, next, nil); err != nil {
			t.Fatal(action, err)
		}
	}
	if _, err := prepare("apply", next, nil); err != nil {
		t.Fatal("new dedicated TLS registration", err)
	}
	plain := fixture()
	for _, test := range []struct {
		desired Spec
		old     *Spec
	}{{plain, &old}, {next, &plain}} {
		if _, err := prepare("apply", test.desired, test.old); !errors.Is(err, ErrUnsupported) {
			t.Fatal(test, err)
		}
	}
}

func TestAnonymousContentIdentityCompatibility(t *testing.T) {
	for _, identity := range []string{"", "disabled", "configured-account", "application-pool", "unknown"} {
		for _, credentials := range []bool{false, true} {
			result := Result{AnonymousIdentity: identity, UsesVirtualDirectoryCredentials: credentials}
			if result.PoolReadsAnonymousContent() != (identity == "application-pool" && !credentials) {
				t.Fatal(result)
			}
		}
	}
}

func TestIISRequestIsolation(t *testing.T) {
	s := fixture()
	for _, action := range []string{"apply", "inspect", "start", "stop"} {
		if _, err := prepare(action, s, nil); err != nil {
			t.Fatal(err)
		}
	}
	other := s
	other.Identity.ProjectID = "32345678-1234-1234-1234-123456789abc"
	if _, err := prepare("apply", s, &other); err == nil {
		t.Fatal("cross-project replacement accepted")
	}
	if _, err := prepare("shell", s, nil); err == nil {
		t.Fatal("arbitrary action accepted")
	}
	if _, err := prepare("start", s, &s); err == nil {
		t.Fatal("unexpected previous definition")
	}
	if len(fixedCommand()) > 11900 {
		t.Fatal("encoded fixed script exceeds command-line budget")
	}
}
