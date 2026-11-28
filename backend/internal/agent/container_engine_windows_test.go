//go:build windows

package agent

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/wincontainer"
	"strings"
	"testing"
	"time"
)

// Opt-in release-cycle test on a dedicated Windows Docker daemon. The two
// releases use different identities of the same immutable, health-checked image.
func TestNativeWindowsContainerLifecycle(t *testing.T) {
	image := os.Getenv("NT_TEST_WINDOWS_CONTAINER_IMAGE")
	if image == "" {
		t.Skip("set NT_TEST_WINDOWS_CONTAINER_IMAGE to a preloaded, immutable Windows test image with HEALTHCHECK")
	}
	cli := os.Getenv("NT_TEST_WINDOWS_DOCKER_BINARY")
	if !filepath.IsAbs(cli) {
		t.Fatal("NT_TEST_WINDOWS_DOCKER_BINARY must be an absolute Docker CLI path")
	}
	ctx, done := context.WithTimeout(context.Background(), 5*time.Minute)
	defer done()
	h, e := containerHost()
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	engine := projectcompose.Client{Binary: cli, Endpoint: "npipe:////./pipe/docker_engine", ConfigDirectory: dir, WorkDirectory: dir}
	repo, _, _ := strings.Cut(image, "@")
	iso := os.Getenv("NT_TEST_WINDOWS_CONTAINER_ISOLATION")
	if iso == "" {
		iso = "process"
	}
	m := wincontainer.Message{Type: wincontainer.Stream, RunID: uuid.NewString(), PlanID: uuid.NewString(), AgentID: uuid.NewString(), AssetID: uuid.NewString(), QueryID: uuid.NewString(), Epoch: 1, Action: "check", Snapshot: strings.Repeat("a", 64), Scope: wincontainer.Scope{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), Repository: repo}, Manifest: wincontainer.Manifest{Format: "nt-windows-container-v1", Image: image, Isolation: iso}}
	m.Candidate, m.CandidateSnapshot = m.RunID, m.Snapshot
	run := func(want string) {
		m.QueryID = uuid.NewString()
		m.Deadline = time.Now().Add(3 * time.Minute)
		r := wincontainer.Execute(ctx, engine, h, m)
		if !r.Valid(m) || r.Reason != want {
			t.Fatalf("%s: %+v", m.Action, r)
		}
		t.Logf("%s: %s host=%s image=%s", m.Action, r.Reason, r.HostBuild, r.ImageBuild)
	}
	t.Cleanup(func() {
		clean, finish := context.WithTimeout(context.Background(), 45*time.Second)
		defer finish()
		ids, e := engine.EngineCommand(clean, "container", "ls", "--all", "--no-trunc", "--filter", "label=io.next-terminal.unit="+m.Scope.UnitID, "--format", "{{.ID}}")
		if e != nil {
			t.Error(e)
			return
		}
		for _, id := range strings.Fields(string(ids)) {
			raw, e := engine.EngineCommand(clean, "container", "inspect", id)
			var rows []struct {
				ID     string
				Config struct{ Labels map[string]string }
			}
			if e != nil || json.Unmarshal(raw, &rows) != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Config.Labels["io.next-terminal.project"] != m.Scope.ProjectID || rows[0].Config.Labels["io.next-terminal.asset"] != m.AssetID {
				t.Error("could not verify test container")
				continue
			}
			if _, e = engine.EngineCommand(clean, "container", "rm", "--force", id); e != nil {
				t.Error(e)
			}
		}
	})
	run("compatible")
	m.Action = "deploy"
	run("healthy")
	first := m
	m.RunID = uuid.NewString()
	m.Previous, m.Candidate = first.RunID, m.RunID
	run("healthy")
	m.Action = "rollback"
	m.RunID = uuid.NewString()
	m.Previous, m.Candidate = m.Candidate, m.Previous
	run("healthy")
}
