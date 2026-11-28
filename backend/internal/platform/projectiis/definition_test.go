package projectiis

import (
	"strings"
	"testing"
)

func fixture() Spec {
	return Spec{Identity: Identity{"12345678-1234-1234-1234-123456789abc", "22345678-1234-1234-1234-123456789abc", "site", "pool"}, PhysicalPath: `D:\网站\release-v1`, ManagedRuntimeVersion: "none", PipelineMode: "Integrated", Bindings: []Binding{{Protocol: "http", IPAddress: "*", Port: 8080}}}
}
func TestIISDefinitionAndBindings(t *testing.T) {
	s := fixture()
	d, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	if d.SiteName != "nt-pdr-"+s.Identity.UnitID+"-site" || d.PoolName != "nt-pdr-"+s.Identity.UnitID+"-pool" {
		t.Fatal(d)
	}
	s.PhysicalPath = `D:\网站\release-v2`
	changed, err := Render(s)
	if err != nil || changed.SHA256 == d.SHA256 {
		t.Fatal(changed, err)
	}
	https := Binding{Protocol: "https", IPAddress: "*", Port: 443, Hostname: "app.example.com", CertificateThumbprint: strings.Repeat("A", 40), SNI: true}
	if ValidateBinding(https) != nil {
		t.Fatal("valid TLS rejected")
	}
	other := https
	other.Hostname = "other.example.com"
	if Overlaps(https, other) {
		t.Fatal("distinct SNI sites overlap")
	}
	other.SNI = false
	if !Overlaps(https, other) {
		t.Fatal("non-SNI socket conflict missed")
	}
	ipv6 := https
	ipv6.IPAddress = "::1"
	if ipv6.Information() != "[::1]:443:app.example.com" {
		t.Fatal(ipv6.Information())
	}
}
func TestIISRejectsUnsafeDefinitions(t *testing.T) {
	for _, change := range []func(*Spec){
		func(s *Spec) { s.PhysicalPath = `C:\` }, func(s *Spec) { s.PhysicalPath = `C:\site\..\private` },
		func(s *Spec) { s.PhysicalPath = `\\host\site` }, func(s *Spec) { s.PhysicalPath = `C:\%TEMP%\site` },
		func(s *Spec) { s.Identity.SiteName = "Default Web Site" }, func(s *Spec) { s.Identity.PoolName = "../pool" },
		func(s *Spec) { s.PipelineMode = "Classic" }, func(s *Spec) { s.ManagedRuntimeVersion = "v2.0" },
		func(s *Spec) { s.Bindings[0].IPAddress = "host" }, func(s *Spec) { s.Bindings[0].Hostname = "*.example.com" },
		func(s *Spec) { s.Bindings[0].SNI = true }, func(s *Spec) { s.Bindings[0].Port = 0 },
		func(s *Spec) { s.Bindings = append(s.Bindings, s.Bindings[0]) },
	} {
		s := fixture()
		change(&s)
		if _, err := Render(s); err == nil {
			t.Fatal("invalid IIS definition accepted", s)
		}
	}
}
