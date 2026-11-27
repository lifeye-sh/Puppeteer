package projectrelease

import (
	"strings"
	"testing"
)

func TestRuntimeTemplatesCrossPlatform(t *testing.T) {
	for _, os := range []string{"linux", "windows"} {
		for _, runtime := range []string{"nodejs", "python", "go", "java", "dotnet", "custom"} {
			t.Run(os+"/"+runtime, func(t *testing.T) {
				mode, dir, interp, user := "systemd", "/opt/orders", "/usr/bin/runtime", "orders"
				if os == "windows" {
					mode = "windows-service"
					dir = `D:\apps\orders`
					interp = dir + `\runtime\tool.exe`
					user = ""
				}
				u := Unit{UnitInput: UnitInput{ProjectInput: ProjectInput{Slug: "orders", Name: "Orders", Version: 7}, TargetOS: os, TargetArch: "amd64", Mode: mode}}
				c := Component{ComponentInput: ComponentInput{Runtime: runtime}}
				options := runtimeTemplates(u, c)
				wantCount := 1
				if os == "windows" {
					wantCount++
				}
				if options[0].RequiresInterpreter {
					wantCount++
				}
				if len(options) != wantCount {
					t.Fatal(options)
				}
				in := RuntimeTemplateInput{ID: options[0].ID, Revision: 1, UnitVersion: 7, Directory: dir, Entry: "dist/app", User: user, Port: 8080}
				if os == "windows" && !options[0].RequiresInterpreter {
					in.Entry = "dist/app.exe"
				}
				if options[0].RequiresInterpreter {
					in.Interpreter = interp
				}
				got, err := templatePreview(u, c, in)
				if err != nil || ValidateRuntime(u, got.Config) != nil {
					t.Fatal(got, err)
				}
				if os == "windows" && (got.Template.Hosting != "wrapper" || got.Config.Process.WorkingDirectory != dir) || os == "linux" && !strings.Contains(got.Config.Process.WorkingDirectory, "current") {
					t.Fatal(got)
				}
				if runtime == "java" && got.Config.Process.Arguments[0] != "-jar" {
					t.Fatal(got)
				}
				for _, entry := range []string{"../escape", "/absolute", "a/../b", "a\\b", "bad\nname", ""} {
					bad := in
					bad.Entry = entry
					if _, err = templatePreview(u, c, bad); err == nil {
						t.Fatal("invalid entry", entry)
					}
				}
				bad := in
				bad.UnitVersion = 6
				if _, err = templatePreview(u, c, bad); err == nil {
					t.Fatal("stale unit")
				}
				bad = in
				bad.Revision = 2
				if _, err = templatePreview(u, c, bad); err == nil {
					t.Fatal("unrecognized template revision")
				}
				if os == "windows" {
					bad = in
					bad.Entry = "NUL.txt"
					if _, err = templatePreview(u, c, bad); err == nil {
						t.Fatal("Windows device entry")
					}
				}
			})
		}
	}
}
func TestRuntimeTemplatesIISAndFiles(t *testing.T) {
	for _, mode := range []string{"iis-static", "iis-aspnet", "files"} {
		runtime := "static"
		if mode == "iis-aspnet" {
			runtime = "dotnet"
		}
		u := Unit{UnitInput: UnitInput{ProjectInput: ProjectInput{Slug: "site", Name: "Site", Version: 1}, TargetOS: "windows", TargetArch: "amd64", Mode: mode}}
		c := Component{ComponentInput: ComponentInput{Runtime: runtime}}
		options := runtimeTemplates(u, c)
		in := RuntimeTemplateInput{ID: options[0].ID, Revision: 1, UnitVersion: 1, Directory: `D:\apps\site`}
		if mode == "iis-aspnet" {
			if len(options) != 2 {
				t.Fatal(options)
			}
			input := in
			input.ID, input.Port = options[1].ID, 8080
			preview, err := templatePreview(u, c, input)
			if err != nil || preview.Config.Deployment.IIS.ManagedRuntimeVersion != "v4.0" {
				t.Fatal(preview, err)
			}
		}
		if mode != "files" {
			in.Port = 8080
		}
		got, err := templatePreview(u, c, in)
		if err != nil || got.Config.Process != nil {
			t.Fatal(got, err)
		}
		if mode != "files" && (got.Config.Deployment.IIS.Bindings[0].Port != 8080 || got.Config.Health.Path != "/") {
			t.Fatal(got)
		}
	}
}
