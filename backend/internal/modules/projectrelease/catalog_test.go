package projectrelease

import "testing"

func TestUnitCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name, kind, runtime, os, arch, mode string
		valid                               bool
	}{
		{"linux-go", "web", "go", "linux", "amd64", "systemd", true},
		{"windows-python", "worker", "python", "windows", "amd64", "windows-service", true},
		{"iis-static", "static", "static", "windows", "amd64", "iis-static", true},
		{"iis-dotnet", "web", "dotnet", "windows", "amd64", "iis-aspnet", true},
		{"iis-node", "web", "nodejs", "windows", "amd64", "iis-proxy", true},
		{"windows-console", "console", "go", "windows", "amd64", "task", true},
		{"windows-desktop", "desktop", "dotnet", "windows", "amd64", "desktop", true},
		{"linux-iis", "web", "dotnet", "linux", "amd64", "iis-aspnet", false},
		{"windows-systemd", "web", "go", "windows", "amd64", "systemd", false},
		{"node-aspnet", "web", "nodejs", "windows", "amd64", "iis-aspnet", false},
		{"static-service", "static", "static", "windows", "amd64", "windows-service", false},
		{"desktop-service", "desktop", "dotnet", "windows", "amd64", "windows-service", false},
		{"windows-containers-not-yet", "web", "go", "windows", "amd64", "docker-compose", false},
		{"unknown-arch", "web", "go", "linux", "mips", "systemd", false},
		{"unknown-mode", "web", "go", "linux", "amd64", "shell-anything", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := UnitInput{ProjectInput: ProjectInput{Slug: "api-test", Name: "API"}, ComponentID: "10000000-0000-4000-8000-000000000001", EnvironmentID: "10000000-0000-4000-8000-000000000002", TargetOS: tc.os, TargetArch: tc.arch, Mode: tc.mode}
			component := Component{ComponentInput: ComponentInput{Kind: tc.kind, Runtime: tc.runtime}}
			if err := ValidateUnit(&input, component); (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
	if ConfigurationCatalog().ExecutionAvailable {
		t.Fatal("definitions advertised as executable")
	}
}
func TestComponentAndEnvironmentInput(t *testing.T) {
	for _, input := range []ComponentInput{
		{ProjectInput: ProjectInput{Slug: "ui", Name: "UI"}, Kind: "static", Runtime: "nodejs"},
		{ProjectInput: ProjectInput{Slug: "ui", Name: "UI"}, Kind: "web", Runtime: "static"},
		{ProjectInput: ProjectInput{Slug: "ui", Name: "UI"}, Kind: "unknown", Runtime: "go"},
	} {
		if ValidateComponent(&input) == nil {
			t.Fatal("accepted incompatible component", input)
		}
	}
	input := EnvironmentInput{ProjectInput: ProjectInput{Slug: "prod", Name: "生产"}, Tier: "unknown"}
	if ValidateEnvironment(&input) == nil {
		t.Fatal("accepted unknown environment tier")
	}
}
