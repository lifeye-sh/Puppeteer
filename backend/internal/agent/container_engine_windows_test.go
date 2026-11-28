//go:build windows

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/wincontainer"
)

// Opt-in release-cycle test on a dedicated Windows Docker daemon. The two
// releases use different identities of the same immutable, health-checked image.
func TestNativeWindowsContainerLifecycle(t *testing.T) {
	image := os.Getenv("NT_TEST_WINDOWS_CONTAINER_IMAGE")
	if image == "" {
		t.Skip("set NT_TEST_WINDOWS_CONTAINER_IMAGE to a preloaded, immutable Windows test image with HEALTHCHECK")
	}
	testNativeWindowsContainerLifecycle(t, image, image, 0)
}

func TestNativeWindowsContainerHTTPUpgradeRollback(t *testing.T) {
	initial, upgrade := os.Getenv("NT_TEST_WINDOWS_CONTAINER_IMAGE"), os.Getenv("NT_TEST_WINDOWS_CONTAINER_IMAGE_V2")
	if upgrade == "" && os.Getenv("NT_TEST_WINDOWS_CONTAINER_HOST_PORT") == "" {
		t.Skip("requires a dedicated Windows engine, two versioned test images and a designated host port")
	}
	if initial == "" || upgrade == "" || initial == upgrade {
		t.Fatal("set two distinct test image digests from the same repository")
	}
	port, err := strconv.Atoi(os.Getenv("NT_TEST_WINDOWS_CONTAINER_HOST_PORT"))
	if err != nil || port < 1024 || port > 65535 {
		t.Fatal("set NT_TEST_WINDOWS_CONTAINER_HOST_PORT to a dedicated free host port in the range 1024-65535")
	}
	testNativeWindowsContainerLifecycle(t, initial, upgrade, port)
}

func checkNativeContainerVersion(t *testing.T, port int, want string) {
	t.Helper()
	if port == 0 {
		return
	}
	client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	url := fmt.Sprintf("http://127.0.0.1:%d/version", port)
	deadline := time.Now().Add(15 * time.Second)
	var observed string
	for time.Now().Before(deadline) {
		response, err := client.Get(url)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(response.Body, 65))
			response.Body.Close()
			observed = fmt.Sprintf("HTTP %d (%d bytes)", response.StatusCode, len(body))
			if readErr == nil && response.StatusCode == http.StatusOK && string(body) == want {
				t.Logf("host port %d GET /version returned 200 and %s", port, want)
				return
			}
		} else {
			observed = err.Error()
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("expected published version %s, last observation: %s", want, observed)
}

func testNativeWindowsContainerLifecycle(t *testing.T, image, upgrade string, port int) {
	t.Helper()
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
	if port != 0 {
		m.Scope.HostPort = port
		m.Manifest.ContainerPort = 8080
	}
	nextManifest := m.Manifest
	nextManifest.Image = upgrade
	if !m.Manifest.Valid(m.Scope) || !nextManifest.Valid(m.Scope) {
		t.Fatal("expected immutable image references from the same repository")
	}
	run := func(want string) {
		m.QueryID = uuid.NewString()
		m.Deadline = time.Now().Add(3 * time.Minute)
		r := wincontainer.Execute(ctx, engine, h, m)
		if !r.Valid(m) || r.Reason != want {
			t.Fatalf("%s: %+v", m.Action, r)
		}
		t.Logf("%s: %s hostBuild=%s imageBuild=%s isolation=%s image=%s candidate=%s", m.Action, r.Reason, r.HostBuild, r.ImageBuild, m.Manifest.Isolation, m.Manifest.Image, m.Candidate)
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
	if port != 0 {
		initialManifest := m.Manifest
		m.Manifest = nextManifest
		run("compatible")
		m.Manifest = initialManifest
	}
	m.Action = "deploy"
	run("healthy")
	checkNativeContainerVersion(t, port, "v1")
	first := m
	m.RunID, m.PlanID = uuid.NewString(), uuid.NewString()
	m.Previous, m.Candidate = first.RunID, m.RunID
	m.Snapshot = strings.Repeat("b", 64)
	m.CandidateSnapshot, m.Manifest = m.Snapshot, nextManifest
	run("healthy")
	checkNativeContainerVersion(t, port, "v2")
	m.Action = "rollback"
	m.RunID, m.PlanID = uuid.NewString(), uuid.NewString()
	m.Previous, m.Candidate = m.Candidate, m.Previous
	m.Snapshot, m.CandidateSnapshot = strings.Repeat("c", 64), first.Snapshot
	m.Manifest = first.Manifest
	run("healthy")
	checkNativeContainerVersion(t, port, "v1")
}
