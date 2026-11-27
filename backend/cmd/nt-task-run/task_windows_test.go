//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projecttaskoutput"
	"puppeteer/backend/internal/platform/winprivate"
)

func TestWindowsTaskChild(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	switch os.Args[len(os.Args)-1] {
	case "success":
		fmt.Fprint(os.Stdout, "hello")
		fmt.Fprint(os.Stderr, "diagnostic")
		if os.WriteFile("answer.txt", []byte("42"), 0600) != nil {
			os.Exit(5)
		}
		os.Exit(3)
	case "timeout":
		time.Sleep(time.Minute)
	}
}
func TestWindowsLocalTaskArchive(t *testing.T) {
	base := t.TempDir()
	work, output := filepath.Join(base, "work"), filepath.Join(base, "results")
	for _, path := range []string{work, output} {
		if err := winprivate.CreateDirectory(path); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(work)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"success", "timeout"} {
		d := projecttaskoutput.Definition{Format: projecttaskoutput.DefinitionFormat, PlanID: uuid.NewString(), SnapshotSHA256: strings.Repeat("a", 64), TargetOS: "windows", TargetArch: "amd64", Process: projecttaskoutput.Command{Executable: exe, WorkingDirectory: work, Arguments: []string{"-test.run=^TestWindowsTaskChild$", "--", mode}, RunTimeoutSeconds: 1, StopTimeoutSeconds: 1}, TaskResult: projecttaskoutput.Contract{SuccessExitCodes: []projecttaskoutput.ExitCode{3}, RequiredFiles: []string{"answer.txt"}}}
		def, zipPath := filepath.Join(base, mode+".json"), filepath.Join(output, mode+".zip")
		raw, _ := json.Marshal(d)
		if err := os.WriteFile(def, raw, 0600); err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		args := append([]string{"-definition", def, "-out", zipPath, "--", exe}, d.Process.Arguments...)
		code, err := run(context.Background(), args, &log)
		if err != nil || (mode == "success" && code != 0) || (mode == "timeout" && code != 1) {
			t.Fatalf("%s: %d %v %s", mode, code, err, log.String())
		}
		packed, err := os.ReadFile(zipPath)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := projecttaskoutput.InspectArchive(t.Context(), packed, d.PlanID, d.SnapshotSHA256, d.TaskResult)
		if err != nil {
			t.Fatal(err)
		}
		if mode == "success" && (receipt.Stdout.Bytes != 5 || receipt.Stderr.Bytes != 10 || receipt.ExitCode == nil || *receipt.ExitCode != 3 || len(receipt.Files) != 1) {
			t.Fatal(receipt)
		}
		if mode == "timeout" && (receipt.Status != "timed_out" || len(receipt.Stale) != 1) {
			t.Fatal(receipt)
		}
		if _, err = run(t.Context(), args, &log); err == nil {
			t.Fatal("archive replay ran the task")
		}
	}
}
