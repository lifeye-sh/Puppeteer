package projectrelease

import (
	"testing"

	"puppeteer/backend/internal/platform/projectiis"
)

func TestDefaultIISTemplatesMatchRegisteredSite(t *testing.T) {
	const projectID = "24af81eb-8216-460a-965d-06ab162e0632"
	const directory = `D:\apps\site`
	for _, scenario := range []struct{ mode, runtime, clr, templateID string }{
		{"iis-static", "static", "none", "windows-iis-static-static"},
		{"iis-aspnet", "dotnet", "none", "windows-iis-aspnet-dotnet"},
		{"iis-aspnet", "dotnet", "v4.0", "windows-iis-aspnet-dotnet-framework"},
		{"iis-proxy", "nodejs", "none", "windows-iis-proxy-nodejs"},
		{"iis-proxy", "python", "none", "windows-iis-proxy-python"},
		{"iis-proxy", "go", "none", "windows-iis-proxy-go"},
	} {
		t.Run(scenario.templateID, func(t *testing.T) {
			unit := Unit{UnitInput: UnitInput{ProjectInput: ProjectInput{Slug: "site", Name: "Site", Version: 1}, TargetOS: "windows", TargetArch: "amd64", Mode: scenario.mode}}
			unit.ID = "bc728729-a678-4e42-88a3-fd0d911e9808"
			component := Component{ComponentInput: ComponentInput{Runtime: scenario.runtime}}
			upstream := 0
			if scenario.mode == "iis-proxy" {
				upstream = 3000
			}
			preview, err := templatePreview(unit, component, RuntimeTemplateInput{ID: scenario.templateID, Revision: RuntimeTemplateRevision, UnitVersion: unit.Version, Directory: directory, Port: 8080, UpstreamPort: upstream})
			if err != nil {
				t.Fatal(err)
			}
			binding, err := iisBinding(PlanSnapshot{ProjectID: projectID, Unit: unit, Runtime: preview.Config})
			if err != nil {
				t.Fatal(err)
			}
			scope := projectiis.Scope{Mode: scenario.mode, Site: projectiis.Spec{
				Identity:     projectiis.Identity{ProjectID: projectID, UnitID: unit.ID, SiteName: unit.Slug, PoolName: unit.Slug},
				PhysicalPath: directory, ManagedRuntimeVersion: scenario.clr, PipelineMode: "Integrated", UpstreamPort: upstream,
				Bindings: []projectiis.Binding{{Protocol: "http", IPAddress: "*", Port: 8080}},
			}}
			digest, err := scope.Digest()
			if err != nil || binding.ScopeSHA256 != digest {
				t.Fatalf("scope mismatch: binding %s, registered %s, err %v", binding.ScopeSHA256, digest, err)
			}
			if _, err := scope.HealthHost(binding.Health); err != nil || binding.Health.Path != "/" {
				t.Fatalf("template health check does not match local site: %v", err)
			}
		})
	}
}
