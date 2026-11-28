//go:build windows

package main

import (
	"context"
	"encoding/json"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/platform/wincontainer"
	"testing"
)

func TestWindowsServiceParsesContainerEnrollment(t *testing.T) {
	c := serviceFixture()
	c.ProbeAssetID = "11111111-1111-4111-8111-111111111111"
	scope := wincontainer.Scope{UnitID: "22222222-2222-4222-8222-222222222222", ProjectID: "33333333-3333-4333-8333-333333333333", Repository: "registry.example.org/team/app", HostPort: 18080, AllowData: true}
	c.WindowsContainerUnits = []agent.WindowsContainerUnit{{Scope: scope, DockerBinary: `C:\Program Files\Docker\docker.exe`, DockerConfig: `C:\ProgramData\NextTerminal\DockerConfig`}}
	raw, _ := json.Marshal(c)
	if _, e := prepareWindowsConfig(context.Background(), "agent.json", raw); e != nil {
		t.Fatal(e)
	}
	c.WindowsContainerUnits = append(c.WindowsContainerUnits, c.WindowsContainerUnits[0])
	raw, _ = json.Marshal(c)
	if _, e := prepareWindowsConfig(context.Background(), "agent.json", raw); e == nil {
		t.Fatal("duplicate scope")
	}
}
