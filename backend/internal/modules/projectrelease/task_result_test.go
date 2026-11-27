package projectrelease

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTaskResultContractValidation(t *testing.T) {
	u, cfg := runtimeFixture("linux", "task")
	old, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(old), "taskResult") {
		t.Fatal("legacy runtime encoding changed")
	}
	cfg.TaskResult = &TaskResultContract{SuccessExitCodes: []TaskExitCode{0, 255}, RequiredFiles: []string{"报表/摘要.json", "报表/明细.csv"}}
	if ValidateRuntime(u, cfg) != nil {
		t.Fatal("valid Linux contract denied")
	}
	cfg.TaskResult.RequiredFiles = []string{"Reports/summary.csv", "reports/detail.csv"}
	if ValidateRuntime(u, cfg) != nil {
		t.Fatal("previously valid task settings became uneditable")
	}
	for _, names := range [][]string{{"a", "A"}, {"a/b/c", "A"}, {"a", "a/b"}, {"../outside"}, {"C:/outside"}, {"logs/*.txt"}, {"CON.txt"}, make([]string, 33)} {
		cfg.TaskResult.RequiredFiles = names
		if ValidateRuntime(u, cfg) == nil {
			t.Fatalf("accepted invalid files %v", names)
		}
	}
	cfg.TaskResult.RequiredFiles = nil
	for _, codes := range [][]TaskExitCode{nil, {0, 0}, {256}, make([]TaskExitCode, 17)} {
		cfg.TaskResult.SuccessExitCodes = codes
		if ValidateRuntime(u, cfg) == nil {
			t.Fatalf("accepted invalid exit codes %v", codes)
		}
	}
	u, cfg = runtimeFixture("windows", "task")
	cfg.TaskResult = &TaskResultContract{SuccessExitCodes: []TaskExitCode{0, 4294967295}}
	if ValidateRuntime(u, cfg) != nil {
		t.Fatal("valid Windows exit code denied")
	}
	u, cfg = runtimeFixture("linux", "systemd")
	cfg.TaskResult = &TaskResultContract{SuccessExitCodes: []TaskExitCode{0}}
	if ValidateRuntime(u, cfg) == nil {
		t.Fatal("accepted task contract on service")
	}
	for _, raw := range []string{"null", "-1", "4294967296", "0.1", `"0"`} {
		var cfg TaskResultContract
		if err := json.Unmarshal([]byte(`{"successExitCodes":[`+raw+`]}`), &cfg); err == nil {
			t.Fatal("accepted invalid JSON exit code", raw)
		}
	}
}
