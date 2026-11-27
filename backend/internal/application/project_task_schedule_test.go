package application

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectTaskScheduleFrozenPreviewAndAccess(t *testing.T) {
	cfg := taskRuntime()
	cfg.TaskResult = &projectrelease.TaskResultContract{SuccessExitCodes: []projectrelease.TaskExitCode{0}}
	platform := projectrelease.TaskScheduleConfig{Owner: "platform", Cron: "15 9 * * *", Timezone: "Asia/Shanghai", Misfire: "fire_once", Overlap: "skip"}
	cfg.TaskSchedule = &platform
	f := freezeTaskPlan(t, cfg)
	runtimeURL := f.unit + "/runtime"

	role := postID(t, f.srv, "/api/admin/roles", map[string]any{"name": "task schedule read", "permissions": []string{"project.manage"}}, f.owner)
	for _, name := range []string{"schedule-view", "schedule-outside"} {
		postID(t, f.srv, "/api/admin/users", userInput(name, []string{role}, nil), f.owner)
	}
	addProjectMember(t, f.srv, f.owner, f.project, "schedule-view", "viewer")
	viewer := loginAs(t, f.srv, "schedule-view")
	outside := loginAs(t, f.srv, "schedule-outside")
	before := time.Now()
	state := readTargets(t, f.srv, viewer, runtimeURL)
	after := time.Now()
	wantConfig := map[string]any{"owner": "platform", "cron": "15 9 * * *", "timezone": "Asia/Shanghai", "misfire": "fire_once", "overlap": "skip"}
	if state["canEdit"] != false || !reflect.DeepEqual(state["config"].(map[string]any)["taskSchedule"], wantConfig) {
		t.Fatalf("viewer runtime schedule = %v", state)
	}
	next, ok := state["taskScheduleNext"].([]any)
	if !ok || len(next) != 5 {
		t.Fatalf("platform preview = %v", state["taskScheduleNext"])
	}
	shanghai := time.FixedZone("UTC+8", 8*60*60)
	var previous time.Time
	for i, value := range next {
		instant, err := time.Parse(time.RFC3339, value.(string))
		local := instant.In(shanghai)
		if err != nil || !instant.After(before) || local.Hour() != 9 || local.Minute() != 15 || local.Second() != 0 {
			t.Fatalf("preview[%d] = %v, err = %v", i, value, err)
		}
		if (i == 0 && instant.After(after.Add(24*time.Hour))) || (i > 0 && instant.Sub(previous) != 24*time.Hour) {
			t.Fatalf("unexpected gap before preview[%d] = %v", i, value)
		}
		previous = instant
	}

	put := projectrelease.RuntimeInput{Version: 4, Config: cfg}
	expect(t, call(t, f.srv.URL, "PUT", runtimeURL, put, viewer, origin), 403)
	expect(t, call(t, f.srv.URL, "GET", runtimeURL, nil, outside, origin), 404)
	expect(t, call(t, f.srv.URL, "PUT", runtimeURL, put, outside, origin), 404)
	for _, invalid := range []projectrelease.TaskScheduleConfig{
		{Owner: "system", Cron: "15 9 * * *"},
		{Owner: "platform", Cron: "bad", Timezone: "UTC", Misfire: "skip", Overlap: "skip"},
		{Owner: "platform", Cron: "15 9 * * *", Timezone: "Invalid/Zone", Misfire: "skip", Overlap: "skip"},
		{Owner: "platform", Cron: "15 9 * * *", Timezone: "UTC", Misfire: "skip", Overlap: "allow"},
	} {
		cfg.TaskSchedule = &invalid
		expect(t, call(t, f.srv.URL, "PUT", runtimeURL, put, f.owner, origin), 422)
	}
	planURL := f.plans + f.plan["id"].(string)
	if readTargets(t, f.srv, f.owner, planURL)["configurationChanged"] != false {
		t.Fatal("rejected writes invalidated the saved plan")
	}
	cfg.TaskSchedule = &projectrelease.TaskScheduleConfig{Owner: "system"}
	put.ClearTaskSchedule = true
	expect(t, call(t, f.srv.URL, "PUT", runtimeURL, put, f.owner, origin), 422)
	put.ClearTaskSchedule = false
	expect(t, call(t, f.srv.URL, "PUT", runtimeURL, put, f.owner, origin), 204)
	expect(t, call(t, f.srv.URL, "PUT", runtimeURL, put, f.owner, origin), 409)

	systemOnly := map[string]any{"owner": "system"}
	previewURL := runtimeURL + "/task-schedule-preview"
	expect(t, call(t, f.srv.URL, "POST", previewURL, platform, viewer, origin), 403)
	expect(t, call(t, f.srv.URL, "POST", previewURL, platform, outside, origin), 404)
	expect(t, call(t, f.srv.URL, "POST", previewURL, cfg.TaskSchedule, f.owner, origin), 422)
	serviceProject, serviceUnit := targetFixture(t, f.srv, f.owner, "schedule-non-task")
	servicePreviewURL := "/api/projects/" + serviceProject + "/units/" + serviceUnit + "/runtime/task-schedule-preview"
	expect(t, call(t, f.srv.URL, "POST", servicePreviewURL, platform, f.owner, origin), 422)
	start := time.Now()
	response := call(t, f.srv.URL, "POST", previewURL, platform, f.owner, origin)
	expect(t, response, 200)
	var proposed []time.Time
	if err := json.Unmarshal(response.body, &proposed); err != nil || len(proposed) != 5 || !proposed[0].After(start) {
		t.Fatalf("proposed platform schedule preview = %s", response.body)
	}
	for _, instant := range proposed {
		if local := instant.In(shanghai); local.Hour() != 9 || local.Minute() != 15 {
			t.Fatalf("proposed times do not match the requested local time: %v", instant)
		}
	}
	state = readTargets(t, f.srv, f.owner, runtimeURL)
	if !reflect.DeepEqual(state["config"].(map[string]any)["taskSchedule"], systemOnly) || state["taskScheduleNext"] != nil ||
		state["unit"].(map[string]any)["version"] != float64(5) {
		t.Fatalf("preview changed the saved system-owned schedule or unit version: %v", state)
	}
	plan := readTargets(t, f.srv, f.owner, planURL)
	snapshotRuntime := plan["snapshot"].(map[string]any)["runtime"].(map[string]any)
	if plan["configurationChanged"] != true || plan["snapshotSha256"] != f.plan["snapshotSha256"] ||
		!reflect.DeepEqual(snapshotRuntime["taskSchedule"], wantConfig) || snapshotRuntime["taskScheduleNext"] != nil {
		t.Fatal("plan lost its frozen platform schedule")
	}

	cfg.TaskSchedule = nil
	put.Version = 5
	expect(t, call(t, f.srv.URL, "PUT", runtimeURL, put, f.owner, origin), 204)
	state = readTargets(t, f.srv, f.owner, runtimeURL)
	if !reflect.DeepEqual(state["config"].(map[string]any)["taskSchedule"], systemOnly) {
		t.Fatal("legacy runtime update removed scheduler ownership")
	}
	cfg.TaskResult = nil
	put.Version, put.ClearTaskSchedule = 6, true
	expect(t, call(t, f.srv.URL, "PUT", runtimeURL, put, f.owner, origin), 204)
	state = readTargets(t, f.srv, f.owner, runtimeURL)
	cleared := state["config"].(map[string]any)
	originalResult := snapshotRuntime["taskResult"]
	if cleared["taskSchedule"] != nil || state["taskScheduleNext"] != nil || originalResult == nil || !reflect.DeepEqual(cleared["taskResult"], originalResult) {
		t.Fatal("clearing the schedule must preserve the omitted result contract")
	}
}
