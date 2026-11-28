package projectrelease

import (
	"bytes"
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"strings"
	"testing"
	"time"
)

func windowsPlanFixture(t *testing.T) (ReleasePlanDetail, WindowsPlanTarget, projectrunner.FileRequest) {
	t.Helper()
	s := projectwindowsjob.Scope{Owner: projectfilejob.Owner{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), TargetID: uuid.NewString(), RunnerID: uuid.NewString()}, Name: "orders", PublicationRoot: `C:\PDR\publications`, WrapperSHA256: strings.Repeat("f", 64), Account: "LocalService"}
	s.Binding = projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: s.Owner.ProjectID, UnitID: s.Owner.UnitID}, ReaderSID: "S-1-5-80-1-2-3-4-5"}
	s.WrapperExecutable = s.PublicationRoot + `\` + s.Binding.Directory() + `\nt-app-runner.exe`
	u := Unit{ID: s.Owner.UnitID, UnitInput: UnitInput{ProjectInput: ProjectInput{Slug: "orders", Name: "Orders", Version: 1}, TargetOS: "windows", TargetArch: "amd64", Mode: "windows-service"}}
	c := Component{ComponentInput: ComponentInput{Runtime: "nodejs"}}
	options := runtimeTemplates(u, c)
	preview, err := templatePreview(u, c, RuntimeTemplateInput{ID: options[0].ID, Revision: 1, UnitVersion: 1, Directory: s.PublicationRoot, Entry: "dist/server.js", Interpreter: s.PublicationRoot + `\runtime\node.exe`, Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	plan := ReleasePlanDetail{ReleasePlan: ReleasePlan{ID: uuid.NewString(), UnitID: u.ID, SnapshotSHA256: strings.Repeat("a", 64)}, Snapshot: PlanSnapshot{Version: 1, ProjectID: s.Owner.ProjectID, Unit: u, Runtime: preview.Config, Artifact: VersionManifestItem{SHA256: strings.Repeat("b", 64), TargetOS: "windows", TargetArch: "amd64"}, Targets: []PlanTarget{{AssetID: s.Owner.TargetID}}}}
	_, plan.SnapshotSHA256, _ = snapshotDigest(plan.Snapshot)
	now := time.Now().UTC()
	f := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: s.Owner.ProjectID, PlanID: plan.ID, PlanSHA256: plan.SnapshotSHA256, RunID: uuid.NewString(), TargetID: s.Owner.TargetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: s.Owner.RunnerID, LeaseEpoch: 1}, UnitID: u.ID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}, ArtifactSHA256: plan.Snapshot.Artifact.SHA256, ArtifactSize: 100, IssuedAt: now, Deadline: now.Add(time.Minute)}
	return plan, WindowsPlanTarget{RunnerID: s.Owner.RunnerID, Platform: f.Platform, Scope: s, ExecutionAllowed: true, RetentionSupported: true}, f
}

func TestWindowsPlanCompilerBindsPayloadAndPlan(t *testing.T) {
	p, target, files := windowsPlanFixture(t)
	q, err := CompileWindowsPreparation(p, files.Binding.TargetID, target, files)
	if err != nil {
		t.Fatal(err)
	}
	if q.Program.Executable != "runtime/node.exe" || q.Program.WorkingDirectory != "." || len(q.Program.Arguments) != 1 || q.Program.Arguments[0] != "dist/server.js" || q.Program.MaxProcesses != 16 {
		t.Fatal(q.Program)
	}
	q.Program.Arguments[0] = "changed"
	if p.Snapshot.Runtime.Process.Arguments[0] != "dist/server.js" {
		t.Fatal("compiler mutated plan arguments")
	}
	r := CheckWindowsPlan(p, files.Binding.TargetID, &target)
	if !r.Compatible || r.CanDeploy {
		t.Fatal(r)
	}
	for _, change := range []func(*projectrunner.FileRequest){
		func(f *projectrunner.FileRequest) { f.Binding.PlanID = uuid.NewString() },
		func(f *projectrunner.FileRequest) { f.Binding.PlanSHA256 = strings.Repeat("c", 64) },
		func(f *projectrunner.FileRequest) { f.Binding.TargetID = uuid.NewString() },
		func(f *projectrunner.FileRequest) { f.Binding.RunnerID = uuid.NewString() },
		func(f *projectrunner.FileRequest) { f.UnitID = uuid.NewString() },
		func(f *projectrunner.FileRequest) { f.Platform.Architecture = "arm64" },
		func(f *projectrunner.FileRequest) { f.ArtifactSHA256 = strings.Repeat("c", 64) },
		func(f *projectrunner.FileRequest) { f.Binding.LeaseEpoch = 0 },
	} {
		altered := files
		change(&altered)
		if _, err := CompileWindowsPreparation(p, files.Binding.TargetID, target, altered); err == nil {
			t.Fatal("accepted changed dispatch binding")
		}
	}
}

func TestWindowsPlanCompatibilityRejectsUnsupportedIntent(t *testing.T) {
	for name, change := range map[string]func(*ReleasePlanDetail, *WindowsPlanTarget){
		"stale": func(p *ReleasePlanDetail, _ *WindowsPlanTarget) { p.ConfigurationChanged = true },
		"native": func(p *ReleasePlanDetail, _ *WindowsPlanTarget) {
			p.Snapshot.Runtime.Deployment.WindowsService.Hosting = ""
			p.Snapshot.Runtime.Deployment.WindowsService.MaxProcesses = 0
		},
		"startup": func(p *ReleasePlanDetail, _ *WindowsPlanTarget) {
			p.Snapshot.Runtime.Deployment.WindowsService.StartMode = "automatic"
		},
		"display": func(p *ReleasePlanDetail, _ *WindowsPlanTarget) {
			p.Snapshot.Runtime.Deployment.WindowsService.DisplayName = "custom"
		},
		"timeout": func(p *ReleasePlanDetail, _ *WindowsPlanTarget) { p.Snapshot.Runtime.Process.StopTimeoutSeconds = 30 },
		"health": func(p *ReleasePlanDetail, _ *WindowsPlanTarget) {
			p.Snapshot.Runtime.Health = HealthConfig{Kind: "none"}
		},
		"variables": func(p *ReleasePlanDetail, _ *WindowsPlanTarget) {
			p.Snapshot.Variables = []EnvironmentVariable{{Name: "PRIVATE_ENV"}}
		},
		"account": func(p *ReleasePlanDetail, _ *WindowsPlanTarget) {
			p.Snapshot.Runtime.Deployment.WindowsService.Account = "LocalSystem"
		},
		"arch":   func(_ *ReleasePlanDetail, t *WindowsPlanTarget) { t.Platform.Architecture = "arm64" },
		"opt-in": func(_ *ReleasePlanDetail, t *WindowsPlanTarget) { t.ExecutionAllowed = false },
		"scope":  func(_ *ReleasePlanDetail, t *WindowsPlanTarget) { t.Scope.Owner.TargetID = uuid.NewString() },
	} {
		t.Run(name, func(t *testing.T) {
			p, target, f := windowsPlanFixture(t)
			change(&p, &target)
			_, p.SnapshotSHA256, _ = snapshotDigest(p.Snapshot)
			r := CheckWindowsPlan(p, f.Binding.TargetID, &target)
			if r.Compatible || r.CanDeploy {
				t.Fatal(r)
			}
			if _, err := CompileWindowsPreparation(p, f.Binding.TargetID, target, f); err == nil {
				t.Fatal("compiled unsupported intent")
			}
		})
	}
	p, target, f := windowsPlanFixture(t)
	p.Snapshot.Runtime.Process.Arguments = []string{"PRIVATE_ARG_MARKER"}
	raw, _ := json.Marshal(CheckWindowsPlan(p, f.Binding.TargetID, &target))
	for _, marker := range []string{"PRIVATE_ARG_MARKER", target.Scope.PublicationRoot, target.Scope.Binding.ReaderSID, target.RunnerID} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Fatal("private detail in report")
		}
	}
	if CheckWindowsPlan(p, f.Binding.TargetID, nil).Compatible {
		t.Fatal("offline target accepted")
	}
}

func TestWindowsWrapperPathAndLegacyEncoding(t *testing.T) {
	for _, path := range []string{`C:\PDR\publications-other\app.exe`, `C:\other\app.exe`, `C:\PDR\publications\..\app.exe`, `C:\PDR\publications\x:stream.exe`, `C:\PDR\publications\\app.exe`, `c:\PDR\publications\app.exe`, `C:/PDR/publications/app.exe`, `C:\PDR\publications\CON.exe`} {
		p, _, _ := windowsPlanFixture(t)
		p.Snapshot.Runtime.Process.Executable = path
		if ValidateRuntime(p.Snapshot.Unit, p.Snapshot.Runtime) == nil {
			t.Fatal("unsafe or ambiguous path", path)
		}
	}
	u, d := deploymentFixture("windows-service")
	old := struct {
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
		StartMode   string `json:"startMode"`
		Account     string `json:"account"`
	}{d.WindowsService.Name, d.WindowsService.DisplayName, d.WindowsService.StartMode, d.WindowsService.Account}
	a, _ := json.Marshal(old)
	b, _ := json.Marshal(d.WindowsService)
	if !bytes.Equal(a, b) || ValidateDeployment(u, d) != nil {
		t.Fatal("legacy digest changed")
	}
	d.WindowsService.Hosting = "unknown"
	if ValidateDeployment(u, d) == nil {
		t.Fatal("unknown host accepted")
	}
}

func TestWindowsWrapperTemplates(t *testing.T) {
	for _, language := range []string{"nodejs", "python", "go", "java", "dotnet", "custom"} {
		t.Run(language, func(t *testing.T) {
			p, _, _ := windowsPlanFixture(t)
			u := p.Snapshot.Unit
			c := Component{ComponentInput: ComponentInput{Runtime: language}}
			options := runtimeTemplates(u, c)
			in := RuntimeTemplateInput{ID: options[0].ID, Revision: 1, UnitVersion: 1, Directory: `C:\apps\orders`, Entry: "app.exe", Port: 8080}
			if options[0].RequiresInterpreter {
				in.Entry = "app/source"
				in.Interpreter = `C:\apps\orders\runtime\runtime.exe`
			}
			v, err := templatePreview(u, c, in)
			if err != nil {
				t.Fatal(err)
			}
			program, err := windowsWrapperProgram(v.Config)
			if err != nil || program.WorkingDirectory != "." {
				t.Fatal(program, err)
			}
			for _, arg := range program.Arguments {
				if strings.Contains(arg, ":") {
					t.Fatal("template bound to a mutable absolute entry path")
				}
			}
			if options[0].RequiresInterpreter {
				in.Interpreter = `C:\external\runtime.exe`
				if _, err = templatePreview(u, c, in); err == nil {
					t.Fatal("external runtime accepted")
				}
			}
		})
	}
}

func TestWindowsPlanNativeEntryRequiresLocalBinding(t *testing.T) {
	p, target, files := windowsPlanFixture(t)
	c := p.Snapshot.Runtime
	c.Deployment.WindowsService.Hosting = "native"
	c.Deployment.WindowsService.MaxProcesses = 0
	c.Process.WorkingDirectory = `C:\Windows\System32`
	target.Scope.NativeWorkingDirectory = c.Process.WorkingDirectory
	target.Scope.NativeExecutable = "runtime/node.exe"
	target.Scope.WrapperExecutable = ""
	target.Scope.WrapperSHA256 = ""
	_, p.SnapshotSHA256, _ = snapshotDigest(p.Snapshot)
	files.Binding.PlanSHA256 = p.SnapshotSHA256
	q, e := CompileWindowsPreparation(p, files.Binding.TargetID, target, files)
	if e != nil || q.Program.Executable != target.Scope.NativeExecutable || q.Program.WorkingDirectory != "." {
		t.Fatal("native plan failed", e)
	}
	target.Scope.NativeExecutable = "another.exe"
	if _, e = CompileWindowsPreparation(p, files.Binding.TargetID, target, files); e == nil {
		t.Fatal("native entry substitution accepted")
	}
	target.Scope.NativeExecutable = q.Program.Executable
	target.Scope.NativeWorkingDirectory = `C:\unsupported`
	if _, e = CompileWindowsPreparation(p, files.Binding.TargetID, target, files); e == nil {
		t.Fatal("unsupported SCM working directory accepted")
	}
}
