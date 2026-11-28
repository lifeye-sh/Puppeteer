//go:build windows || linux

package main

import (
	"bytes"

	"encoding/json"
	"fmt"
	"github.com/google/uuid"

	"io"
	"net/http"
	"net/http/httptest"
	"os"

	"path/filepath"
	"puppeteer/backend/internal/platform/projecttaskoutput"

	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEnrolledLocalTask(t *testing.T) {
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		t.Skip("requires a non-root task account")
	}
	base := t.TempDir()
	work, output, config := filepath.Join(base, "work"), filepath.Join(base, "output"), filepath.Join(base, "config")
	for _, p := range []string{work, output, config} {
		if err := makeTaskTestDirectory(p); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	d := projecttaskoutput.Definition{Format: projecttaskoutput.DefinitionFormat, PlanID: uuid.NewString(), SnapshotSHA256: strings.Repeat("a", 64), TargetOS: runtime.GOOS, TargetArch: runtime.GOARCH, Process: projecttaskoutput.Command{Executable: exe, WorkingDirectory: work, Arguments: []string{"-test.run=^TestTaskSampleProgram$", "--", "success"}, RunTimeoutSeconds: 10, StopTimeoutSeconds: 1}, TaskResult: projecttaskoutput.Contract{SuccessExitCodes: []projecttaskoutput.ExitCode{3}, RequiredFiles: []string{"answer.txt"}}}
	raw, _ := json.Marshal(d)
	packet := projecttaskoutput.BindingPacket{ID: uuid.NewString(), Token: strings.Repeat("d", 64), Owner: "system", Definition: raw}
	packed, _ := json.Marshal(packet)
	packetPath := filepath.Join(base, "packet.json")
	if err := os.WriteFile(packetPath, packed, 0600); err != nil {
		t.Fatal(err)
	}
	runID := uuid.NewString()
	result := make(chan projecttaskoutput.Receipt, 1)
	var mu sync.Mutex
	claimed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+packet.Token {
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/api/project-task-bindings/" + packet.ID + "/poll":
			var poll projecttaskoutput.Poll
			if json.NewDecoder(r.Body).Decode(&poll) != nil {
				w.WriteHeader(422)
				return
			}
			assignment := projecttaskoutput.Assignment{Action: "idle"}
			mu.Lock()
			if !claimed && poll.Mode == "tick" {
				claimed = true
				assignment = projecttaskoutput.Assignment{Action: "run", RunID: runID}
			}
			mu.Unlock()
			json.NewEncoder(w).Encode(assignment)
		case "/api/project-task-bindings/" + packet.ID + "/result":
			data, e := io.ReadAll(io.LimitReader(r.Body, 17<<20))
			if e != nil {
				w.WriteHeader(400)
				return
			}
			receipt, e := projecttaskoutput.InspectArchive(r.Context(), data, d.PlanID, d.SnapshotSHA256, d.TaskResult)
			if e != nil {
				http.Error(w, "invalid archive", 422)
				return
			}
			result <- receipt
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	state := filepath.Join(config, "binding.json")
	args := append([]string{"-packet", packetPath, "-state", state, "-server", server.URL, "-out-dir", output, "--", exe}, d.Process.Arguments...)
	var log bytes.Buffer
	if code, err := bindingEnroll(t.Context(), args, &log); err != nil || code != 0 {
		t.Fatalf("enroll: %d %v", code, err)
	}
	native := os.Getenv("NT_TASK_SCHEDULER_TEST_RUNNER")
	if native != "" {
		name := "nt-pdr-task-" + packet.ID
		cleanup, err := activateNativeTestSchedule(t.Context(), name, native, state, &log)
		if err != nil {
			t.Fatalf("register native scheduler: %v %s", err, log.String())
		}
		defer func() {
			if err := cleanup(); err != nil {
				t.Errorf("uninstall native scheduler: %v %s", err, log.String())
			}
		}()

	} else {
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chdir(cwd) })
		if code, err := bindingTick(t.Context(), []string{"-state", state}, &log); err != nil || code != 0 {
			t.Fatalf("tick: %d %v", code, err)
		}
	}
	select {
	case receipt := <-result:
		if receipt.Status != "succeeded" || receipt.RunID != runID || receipt.Stdout.Bytes != 5 || receipt.Stderr.Bytes != 10 {
			t.Fatal(receipt)
		}
	case <-time.After(50 * time.Second):
		t.Fatal("timed out waiting for registered task result", fmt.Sprint(log.String()))
	}
}

func TestTaskSampleProgram(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	if os.Args[len(os.Args)-1] != "success" {
		os.Exit(5)
	}
	fmt.Fprint(os.Stdout, "hello")
	fmt.Fprint(os.Stderr, "diagnostic")
	if os.WriteFile("answer.txt", []byte("42"), 0600) != nil {
		os.Exit(5)
	}
	os.Exit(3)
}
