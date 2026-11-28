package projectrelease

import "testing"

func TestSystemdTemplateGroup(t *testing.T) {
	u := Unit{UnitInput: UnitInput{ProjectInput: ProjectInput{Slug: "orders", Name: "Orders", Version: 1}, Mode: "systemd", TargetOS: "linux", TargetArch: "amd64"}}
	c := Component{ComponentInput: ComponentInput{Runtime: "nodejs"}}
	input := RuntimeTemplateInput{UnitVersion: 1, Revision: 1, ID: "linux-systemd-nodejs", Directory: "/srv/orders", Interpreter: "/opt/node/bin/node", Entry: "server.cjs", User: "app", Port: 8123}
	for _, tc := range []struct{ group, want string }{{"", "app"}, {"apps", "apps"}, {"root", ""}, {"app group", ""}} {
		input.Group = tc.group
		preview, e := templatePreview(u, c, input)
		if tc.want == "" {
			if e == nil {
				t.Fatalf("accepted invalid group %q", tc.group)
			}
			continue
		}
		if e != nil || preview.Config.Deployment.Systemd.Group != tc.want {
			t.Fatalf("group %q: expected %q, error %v", tc.group, tc.want, e)
		}
	}
	input.Group = "apps"
	preview, e := templatePreview(u, c, input)
	if e != nil {
		t.Fatal(e)
	}
	// Historical configurations may lack a group. Reading and hashing them
	// preserves exactly what was reviewed. Deployment still requires a match.
	preview.Config.Deployment.Systemd.Group = ""
	if e = ValidateRuntime(u, preview.Config); e != nil || preview.Config.Deployment.Systemd.Group != "" {
		t.Fatalf("legacy configuration changed: %v", e)
	}
}
