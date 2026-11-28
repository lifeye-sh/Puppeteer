package projectrelease

import (
	"bytes"
	"encoding/json"
	"puppeteer/backend/internal/platform/projectcompose"
	"strings"
	"testing"
)

func deploymentFixture(mode string) (Unit, *DeploymentConfig) {
	u := Unit{UnitInput: UnitInput{TargetOS: "linux", Mode: mode}}
	d := &DeploymentConfig{Directory: "/opt/apps/orders", RetainVersions: 3}
	switch mode {
	case "systemd":
		d.Systemd = &SystemdConfig{Name: "orders", User: "orders", Restart: "on-failure", Enabled: true}
	case "windows-service":
		u.TargetOS = "windows"
		d.Directory = `D:\应用\orders`
		d.WindowsService = &WindowsServiceConfig{Name: "orders", DisplayName: "订单服务", StartMode: "automatic", Account: "LocalService"}
	case "iis-static", "iis-aspnet":
		u.TargetOS = "windows"
		d.Directory = `D:\网站\orders`
		d.IIS = &IISConfig{SiteName: "orders", ApplicationPool: "orders-pool", ManagedRuntimeVersion: "none", PipelineMode: "Integrated", Bindings: []IISBinding{{Protocol: "http", IPAddress: "*", Port: 8080}}}
	}
	return u, d
}

func TestDeploymentValidation(t *testing.T) {
	for _, mode := range []string{"files", "systemd", "windows-service", "iis-static", "iis-aspnet"} {
		u, d := deploymentFixture(mode)
		if err := ValidateDeployment(u, d); err != nil {
			t.Fatal(mode, err)
		}
	}
	for _, tc := range []struct {
		name, mode string
		change     func(*Unit, *DeploymentConfig)
	}{
		{"root", "files", func(u *Unit, d *DeploymentConfig) { d.Directory = "/" }},
		{"traversal", "files", func(u *Unit, d *DeploymentConfig) { d.Directory = "/opt/../app" }},
		{"duplicate-separator", "files", func(u *Unit, d *DeploymentConfig) { d.Directory = "/opt//app" }},
		{"drive-root", "windows-service", func(u *Unit, d *DeploymentConfig) { d.Directory = `C:\` }},
		{"unc", "windows-service", func(u *Unit, d *DeploymentConfig) { d.Directory = `\\host\app` }},
		{"stream", "windows-service", func(u *Unit, d *DeploymentConfig) { d.Directory = `C:\app:stream` }},
		{"retention-zero", "files", func(u *Unit, d *DeploymentConfig) { d.RetainVersions = 0 }},
		{"retention-limit", "files", func(u *Unit, d *DeploymentConfig) { d.RetainVersions = 21 }},
		{"extra-mode", "files", func(u *Unit, d *DeploymentConfig) { d.Systemd = &SystemdConfig{} }},
		{"missing-mode", "systemd", func(u *Unit, d *DeploymentConfig) { d.Systemd = nil }},
		{"wrong-os", "systemd", func(u *Unit, d *DeploymentConfig) { u.TargetOS = "windows"; d.Directory = `C:\app` }},
		{"unit-template", "systemd", func(u *Unit, d *DeploymentConfig) { d.Systemd.Name = "app@%i" }},
		{"user-injection", "systemd", func(u *Unit, d *DeploymentConfig) { d.Systemd.User = "app\nExecStart=/bin/sh" }},
		{"restart-invalid", "systemd", func(u *Unit, d *DeploymentConfig) { d.Systemd.Restart = "invalid" }},
		{"service-name", "windows-service", func(u *Unit, d *DeploymentConfig) { d.WindowsService.Name = "app/service" }},
		{"display-control", "windows-service", func(u *Unit, d *DeploymentConfig) { d.WindowsService.DisplayName = "app\r\nservice" }},
		{"service-domain-account", "windows-service", func(u *Unit, d *DeploymentConfig) { d.WindowsService.Account = `DOMAIN\user` }},
		{"service-start", "windows-service", func(u *Unit, d *DeploymentConfig) { d.WindowsService.StartMode = "disabled" }},
		{"iis-pool-path", "iis-static", func(u *Unit, d *DeploymentConfig) { d.IIS.ApplicationPool = "../pool" }},
		{"static-clr", "iis-static", func(u *Unit, d *DeploymentConfig) { d.IIS.ManagedRuntimeVersion = "v4.0" }},
		{"classic-without-clr", "iis-aspnet", func(u *Unit, d *DeploymentConfig) { d.IIS.PipelineMode = "Classic" }},
		{"empty-bindings", "iis-static", func(u *Unit, d *DeploymentConfig) { d.IIS.Bindings = nil }},
		{"duplicate-binding", "iis-static", func(u *Unit, d *DeploymentConfig) { d.IIS.Bindings = append(d.IIS.Bindings, d.IIS.Bindings[0]) }},
		{"overlapping-binding", "iis-static", func(u *Unit, d *DeploymentConfig) {
			b := d.IIS.Bindings[0]
			b.IPAddress = "127.0.0.1"
			d.IIS.Bindings = append(d.IIS.Bindings, b)
		}},
		{"binding-limit", "iis-static", func(u *Unit, d *DeploymentConfig) { d.IIS.Bindings = make([]IISBinding, 17) }},
		{"unsupported-mode", "files", func(u *Unit, d *DeploymentConfig) { u.Mode = "docker-compose" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, d := deploymentFixture(tc.mode)
			tc.change(&u, d)
			if ValidateDeployment(u, d) == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}

func TestIISBindingValidation(t *testing.T) {
	u, d := deploymentFixture("iis-aspnet")
	valid := IISBinding{Protocol: "https", IPAddress: "::1", Port: 443, Hostname: "orders.example.com", CertificateThumbprint: strings.Repeat("A", 40), SNI: true}
	d.IIS.Bindings = []IISBinding{valid}
	d.IIS.ManagedRuntimeVersion = "v4.0"
	d.IIS.PipelineMode = "Classic"
	if err := ValidateDeployment(u, d); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*IISBinding){
		func(b *IISBinding) { b.Protocol = "ftp" }, func(b *IISBinding) { b.Port = 65536 },
		func(b *IISBinding) { b.IPAddress = "hostname" }, func(b *IISBinding) { b.IPAddress = "fe80::1%eth0" },
		func(b *IISBinding) { b.IPAddress = "::ffff:127.0.0.1" }, func(b *IISBinding) { b.IPAddress = "0:0:0:0:0:0:0:1" },
		func(b *IISBinding) { b.Hostname = "" }, func(b *IISBinding) { b.Hostname = "127.0.0.1" },
		func(b *IISBinding) { b.Hostname = "App.EXAMPLE.com" }, func(b *IISBinding) { b.Hostname = "app.example.com." },
		func(b *IISBinding) { b.Hostname = "*.example.com" }, func(b *IISBinding) { b.Hostname = "http://example.com" },
		func(b *IISBinding) { b.CertificateThumbprint = "" }, func(b *IISBinding) { b.CertificateThumbprint = strings.Repeat("a", 40) },
		func(b *IISBinding) { b.Protocol = "http" },
	} {
		b := valid
		mutate(&b)
		d.IIS.Bindings = []IISBinding{b}
		if ValidateDeployment(u, d) == nil {
			t.Fatalf("invalid binding accepted: %+v", b)
		}
	}
}

func TestRuntimeDeploymentAndLegacyEncoding(t *testing.T) {
	u, cfg := runtimeFixture("linux", "systemd")
	// Compare against the exact pre-extension field layout used by saved plans.
	legacy := struct {
		Process *ProcessConfig `json:"process"`
		Health  HealthConfig   `json:"health"`
	}{cfg.Process, cfg.Health}
	old, _ := json.Marshal(legacy)
	current, _ := json.Marshal(cfg)
	if !bytes.Equal(old, current) {
		t.Fatal("legacy runtime encoding changed")
	}
	_, d := deploymentFixture("systemd")
	cfg.Deployment = d
	if err := ValidateRuntime(u, cfg); err != nil {
		t.Fatal(err)
	}
	snapshot := PlanSnapshot{Runtime: cfg}
	_, before, _ := snapshotDigest(snapshot)
	d.Systemd.Name = "other"
	_, after, _ := snapshotDigest(snapshot)
	if before == after {
		t.Fatal("service configuration not bound to snapshot digest")
	}
	d.Systemd = nil
	if ValidateRuntime(u, cfg) == nil {
		t.Fatal("none health bypassed deployment validation")
	}
}

func TestComposeDeploymentSnapshot(t *testing.T) {
	u := Unit{UnitInput: UnitInput{TargetOS: "linux", Mode: "docker-compose"}}
	d := &DeploymentConfig{Directory: "/opt/apps/compose", RetainVersions: 3, Compose: &projectcompose.Config{Services: []projectcompose.Service{{Name: "web", Image: "docker.io/library/node@sha256:" + strings.Repeat("a", 64), UID: 1000, GID: 1000, MemoryMiB: 128, CPUPercent: 100, PIDs: 64, Restart: "on-failure"}}}}
	cfg := &RuntimeConfig{Health: HealthConfig{Kind: "none"}, Deployment: d}
	if err := ValidateRuntime(u, cfg); err != nil {
		t.Fatal(err)
	}
	_, before, _ := snapshotDigest(PlanSnapshot{Runtime: cfg})
	d.Compose.Services[0].Image = "docker.io/library/node@sha256:" + strings.Repeat("b", 64)
	_, after, _ := snapshotDigest(PlanSnapshot{Runtime: cfg})
	if before == after {
		t.Fatal("Compose image not bound to plan")
	}
	d.Compose.Services[0].Image = "node:latest"
	if ValidateRuntime(u, cfg) == nil {
		t.Fatal("mutable image accepted")
	}
	u.Mode = "files"
	if ValidateRuntime(u, cfg) == nil {
		t.Fatal("cross-mode compose accepted")
	}
}
