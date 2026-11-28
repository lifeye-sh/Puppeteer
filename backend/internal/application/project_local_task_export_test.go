package application

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

func localReportRuntime() *projectrelease.RuntimeConfig {
	cfg := taskRuntime()
	cfg.Process.Executable = "/usr/local/bin/python3"
	cfg.Process.Arguments = []string{"report.py", "weekly report"}
	cfg.Process.WorkingDirectory = "/tmp/nt-task-work"
	cfg.Process.RunTimeoutSeconds = 8
	cfg.Process.StopTimeoutSeconds = 1
	cfg.TaskResult = &projectrelease.TaskResultContract{SuccessExitCodes: []projectrelease.TaskExitCode{0, 3}, RequiredFiles: []string{"reports/summary.json"}}
	return cfg
}

func TestProjectLocalTaskDefinitionExport(t *testing.T) {
	cfg := localReportRuntime()
	f := freezeTaskPlan(t, cfg)
	id := f.plan["id"].(string)
	path := f.plans + id + "/local-task-definition"
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(f.owner)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" ||
		res.Header.Get("Content-Disposition") != `attachment; filename="task-`+id+`.json"` {
		t.Fatalf("unexpected export status or headers: %d", res.StatusCode)
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var got projecttaskoutput.Definition
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&got); err != nil {
		t.Fatal(err)
	}
	want := projecttaskoutput.Definition{
		Format: projecttaskoutput.DefinitionFormat, PlanID: id, SnapshotSHA256: f.plan["snapshotSha256"].(string),
		TargetOS: "linux", TargetArch: "amd64", TaskResult: *cfg.TaskResult,
		Process: projecttaskoutput.Command{
			Executable: "/usr/local/bin/python3", Arguments: []string{"report.py", "weekly report"},
			WorkingDirectory: "/tmp/nt-task-work", RunTimeoutSeconds: 8, StopTimeoutSeconds: 1,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("local definition differs from the frozen task")
	}
	role := postID(t, f.srv, "/api/admin/roles", map[string]any{"name": "local task export", "permissions": []string{"project.manage"}}, f.owner)
	for _, name := range []string{"local-task-view", "local-task-edit", "local-task-outside"} {
		postID(t, f.srv, "/api/admin/users", userInput(name, []string{role}, nil), f.owner)
	}
	addProjectMember(t, f.srv, f.owner, f.project, "local-task-view", "viewer")
	addProjectMember(t, f.srv, f.owner, f.project, "local-task-edit", "maintainer")
	for _, tc := range []struct {
		user   string
		status int
	}{{"local-task-view", 403}, {"local-task-edit", 403}, {"local-task-outside", 404}} {
		resp := call(t, f.srv.URL, "GET", path, nil, loginAs(t, f.srv, tc.user), origin)
		expect(t, resp, tc.status)
		if bytes.Contains(resp.body, []byte(cfg.Process.WorkingDirectory)) || bytes.Contains(resp.body, []byte(got.SnapshotSHA256)) {
			t.Fatal("access denial disclosed task details")
		}
	}
	cfg.Process.Arguments = []string{"new.py"}
	expect(t, call(t, f.srv.URL, "PUT", f.unit+"/runtime", projectrelease.RuntimeInput{Config: cfg, Version: 4}, f.owner, origin), 204)
	expect(t, call(t, f.srv.URL, "GET", path, nil, f.owner, origin), 409)

	// Opt-in bridge to the offline CLI acceptance. Only the checked response
	// from this synthetic, non-secret report task may be exported.
	if file := os.Getenv("NT_PDR13_EXPORT_FILE"); file != "" {
		if !filepath.IsAbs(file) {
			t.Fatal("NT_PDR13_EXPORT_FILE must be an absolute, new file")
		}
		dst, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := dst.Write(data)
		closeErr := dst.Close()
		if writeErr != nil || closeErr != nil {
			t.Fatalf("write exported definition: %v, %v", writeErr, closeErr)
		}
	}
}

func TestProjectLocalTaskDefinitionPolicy(t *testing.T) {
	cfg := localReportRuntime()
	cfg.TaskSchedule = &projectrelease.TaskScheduleConfig{Owner: "system"}
	f := freezeTaskPlan(t, cfg)
	base := "/api/projects/" + f.project
	snapshot := f.plan["snapshot"].(map[string]any)
	env := snapshot["environment"].(map[string]any)
	envPath := base + "/environments/" + env["id"].(string)
	export := func(id string, status int) {
		t.Helper()
		expect(t, call(t, f.srv.URL, "GET", f.plans+id+"/local-task-definition", nil, f.owner, origin), status)
	}
	newPlan := func(name string) string {
		t.Helper()
		items := configProject(t, f.srv.URL, f.owner, f.project)
		unit := items["units"].([]any)[0].(map[string]any)
		environment := items["environments"].([]any)[0].(map[string]any)
		return postID(t, f.srv, base+"/plans", map[string]any{
			"name": name, "unitId": unit["id"], "releaseVersionId": f.plan["releaseVersionId"],
			"manifestSha256": snapshot["manifestSha256"], "unitVersion": unit["version"],
			"componentVersion": 1, "environmentVersion": environment["version"],
		}, f.owner)
	}
	export(f.plan["id"].(string), 200)
	role := postID(t, f.srv, "/api/admin/roles", map[string]any{"name": "local definition maintainer", "permissions": []string{"project.manage"}}, f.owner)
	editorID := postID(t, f.srv, "/api/admin/users", userInput("task-no-deploy", []string{role}, nil), f.owner)
	addProjectMember(t, f.srv, f.owner, f.project, "task-no-deploy", "maintainer")
	editor := loginAs(t, f.srv, "task-no-deploy")
	asset := snapshot["targets"].([]any)[0].(map[string]any)["assetId"]
	postID(t, f.srv, "/api/admin/grants", map[string]any{"userId": editorID, "resourceId": asset}, f.owner)
	planURL := f.plans + f.plan["id"].(string)
	visible := readTargets(t, f.srv, editor, planURL)
	if visible["canEdit"] != true || visible["snapshotRedacted"] != false {
		t.Fatal("maintainer should see the complete plan")
	}
	expect(t, call(t, f.srv.URL, "GET", planURL+"/local-task-definition", nil, editor, origin), 403)

	cfg.TaskSchedule = &projectrelease.TaskScheduleConfig{Owner: "platform", Cron: "15 9 * * *", Timezone: "UTC", Misfire: "skip", Overlap: "skip"}
	expect(t, call(t, f.srv.URL, "PUT", f.unit+"/runtime", projectrelease.RuntimeInput{Config: cfg, Version: 4}, f.owner, origin), 204)
	export(newPlan("scheduled-by-platform"), 409)
	cfg.TaskSchedule = nil
	expect(t, call(t, f.srv.URL, "PUT", f.unit+"/runtime", projectrelease.RuntimeInput{Config: cfg, Version: 5, ClearTaskSchedule: true}, f.owner, origin), 204)
	policy := map[string]any{"configure": []string{}, "deploy": []string{}, "approve": []string{}, "operate": []string{}, "requireApproval": true}
	expect(t, call(t, f.srv.URL, "PUT", envPath+"/access-policy", map[string]any{"version": 1, "policy": policy}, f.owner, origin), 200)
	export(newPlan("approval-required"), 409)
	policy["requireApproval"] = false
	expect(t, call(t, f.srv.URL, "PUT", envPath+"/access-policy", map[string]any{"version": 2, "policy": policy}, f.owner, origin), 200)
	variables := []any{map[string]any{"name": "PROJECT_SETTING", "value": "isolated sample"}}
	expect(t, call(t, f.srv.URL, "PUT", envPath+"/variables", map[string]any{"version": 3, "items": variables}, f.owner, origin), 204)
	export(newPlan("requires-environment"), 409)
	expect(t, call(t, f.srv.URL, "PUT", envPath+"/variables", map[string]any{"version": 4, "items": []any{}}, f.owner, origin), 204)
	update := environmentInput()
	update["version"], update["tier"] = 5, "staging"
	expect(t, call(t, f.srv.URL, "PUT", envPath, update, f.owner, origin), 200)
	export(newPlan("staging-report"), 200)
	update["version"], update["tier"] = 6, "production"
	expect(t, call(t, f.srv.URL, "PUT", envPath, update, f.owner, origin), 200)
	export(newPlan("production-report"), 409)
}
