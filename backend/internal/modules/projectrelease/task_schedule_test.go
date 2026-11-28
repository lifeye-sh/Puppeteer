package projectrelease

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTaskSchedulePreview(t *testing.T) {
	c := TaskScheduleConfig{Owner: "platform", Cron: "30 2 * * *", Timezone: "America/New_York", Misfire: "fire_once", Overlap: "skip"}
	// 02:30 exists on March 8. The next day jumps from 01:59 to 03:00.
	after := time.Date(2025, 3, 8, 7, 30, 0, 0, time.UTC)
	runs, err := c.Preview(after)
	if err != nil || len(runs) != 5 {
		t.Fatalf("unexpected schedule preview %v: %v", runs, err)
	}
	for i, run := range runs {
		want := time.Date(2025, 3, 10+i, 6, 30, 0, 0, time.UTC)
		if !run.Equal(want) || run.Location() != time.UTC {
			t.Fatalf("occurrence %d is %s, want %s UTC", i, run, want)
		}
	}
	// The eight-year gap across 2100 must not hide valid later leap days.
	c.Cron, c.Timezone = "0 0 29 2 *", "UTC"
	runs, err = c.Preview(time.Date(2096, 3, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(runs) != 5 || runs[0].Year() != 2104 || runs[4].Year() != 2120 {
		t.Fatal("valid leap days were lost from the preview", runs, err)
	}
	system := TaskScheduleConfig{Owner: "system"}
	if runs, err := system.Preview(after); err != nil || len(runs) != 0 {
		t.Fatal("system scheduling unexpectedly produced a platform occurrence", runs, err)
	}
}

func TestTaskScheduleRuntimeValidation(t *testing.T) {
	platform := TaskScheduleConfig{Owner: "platform", Cron: "*/15 * * * *", Timezone: "Asia/Shanghai", Misfire: "skip", Overlap: "skip"}
	for _, target := range []string{"linux", "windows"} {
		unit, cfg := runtimeFixture(target, "task")
		legacy, err := json.Marshal(cfg)
		if err != nil || strings.Contains(string(legacy), "taskSchedule") {
			t.Fatal("legacy runtime encoding changed", err)
		}
		for _, schedule := range []TaskScheduleConfig{platform, {Owner: "system"}} {
			cfg.TaskSchedule = &schedule
			if err := ValidateRuntime(unit, cfg); err != nil {
				t.Fatal(target, schedule, err)
			}
		}
	}
	unit, cfg := runtimeFixture("linux", "systemd")
	cfg.TaskSchedule = &platform
	if ValidateRuntime(unit, cfg) == nil {
		t.Fatal("service allowed a task schedule")
	}
}

func TestTaskScheduleRejectsConflictingOrInvalidSettings(t *testing.T) {
	unit, cfg := runtimeFixture("linux", "task")
	template := TaskScheduleConfig{Owner: "platform", Cron: "*/10 * * * *", Timezone: "UTC", Misfire: "skip", Overlap: "skip"}
	for name, change := range map[string]func(*TaskScheduleConfig){
		"missing owner": func(c *TaskScheduleConfig) { c.Owner = "" },
		"both owners":   func(c *TaskScheduleConfig) { c.Owner = "system" },
		"bad owner":     func(c *TaskScheduleConfig) { c.Owner = "local" },
		"six fields":    func(c *TaskScheduleConfig) { c.Cron = "0 */10 * * * *" },
		"no date":       func(c *TaskScheduleConfig) { c.Cron = "0 0 31 2 *" },
		"embedded zone": func(c *TaskScheduleConfig) { c.Cron = "TZ=UTC 0 * * * *" },
		"bad timezone":  func(c *TaskScheduleConfig) { c.Timezone = "Missing/Zone" },
		"host timezone": func(c *TaskScheduleConfig) { c.Timezone = "Local" },
		"bad misfire":   func(c *TaskScheduleConfig) { c.Misfire = "all" },
		"bad overlap":   func(c *TaskScheduleConfig) { c.Overlap = "parallel" },
	} {
		t.Run(name, func(t *testing.T) {
			c := template
			change(&c)
			cfg.TaskSchedule = &c
			if ValidateRuntime(unit, cfg) == nil {
				t.Fatal("accepted", c)
			}
		})
	}
}
