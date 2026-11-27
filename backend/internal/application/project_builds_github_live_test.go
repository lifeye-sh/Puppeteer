package application

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectsource"
)

// Opt in with an authorized repository, immutable workflow tag, fixed commit,
// disposable in-memory PostgreSQL, and a GitHub credential passed on stdin.
func TestProjectGitHubBuildEndToEnd(t *testing.T) {
	repo := os.Getenv("NT_PDR_GITHUB_LIVE_REPO")
	if repo == "" {
		t.Skip("authorized live GitHub repository required")
	}
	tag, sha := os.Getenv("NT_PDR_GITHUB_LIVE_TAG"), os.Getenv("NT_PDR_GITHUB_LIVE_SHA")
	secretBytes, err := io.ReadAll(io.LimitReader(os.Stdin, 16385))
	if err != nil || len(secretBytes) == 0 || len(secretBytes) > 16384 {
		t.Fatal("supply the repository credential on stdin")
	}
	defer clear(secretBytes)
	token := strings.TrimSpace(string(secretBytes))
	p, a, srv := r02Server(t, false)
	a.config.VaultKey = make([]byte, 32)
	rand.Read(a.config.VaultKey)
	owner := loginAs(t, srv, "accept-admin")
	project, _ := targetFixture(t, srv, owner, "github-build-real")
	component := configProject(t, srv.URL, owner, project)["components"].([]any)[0].(map[string]any)["id"].(string)
	base := "/api/projects/" + project
	secret := postID(t, srv, base+"/secrets", projectrelease.SecretInput{Name: "GITHUB_BUILD", Value: token}, owner)
	source := postID(t, srv, base+"/sources", projectrelease.SourceInput{Name: "GitHub Actions live", Kind: "github", ComponentID: component, Endpoint: "https://api.github.com", Repository: repo, WorkflowFile: "nt-release.yml", WorkflowTag: tag, SecretID: secret, SecretVersion: 1}, owner)
	start := func() projectrelease.BuildRun {
		t.Helper()
		in := projectrelease.BuildInput{CommitSHA: sha, SourceVersion: 1, IdempotencyKey: uuid.NewString()}
		path := base + "/sources/" + source + "/builds"
		r := call(t, srv.URL, "POST", path, in, owner, origin)
		expect(t, r, 200)
		var run projectrelease.BuildRun
		decodeTest(t, r.body, &run)
		t.Logf("dispatch %s queue=%d commit=%s workflow=%s", run.ID, run.QueueID, run.CommitSHA, run.WorkflowSHA)
		replay := call(t, srv.URL, "POST", path, in, owner, origin)
		expect(t, replay, 200)
		if object(t, replay)["id"] != run.ID || run.CommitSHA != sha || run.WorkflowSHA == "" {
			t.Fatal("build replay or revision mismatch")
		}
		return run
	}
	action := func(run projectrelease.BuildRun, name string, args map[string]any) result {
		return call(t, srv.URL, "POST", base+"/build-runs/"+run.ID+"/"+name, args, owner, origin)
	}
	poll := func(run projectrelease.BuildRun, want string) projectrelease.BuildRun {
		t.Helper()
		for deadline := time.Now().Add(8 * time.Minute); time.Now().Before(deadline); {
			r := action(run, "refresh", map[string]any{})
			expect(t, r, 200)
			decodeTest(t, r.body, &run)
			if run.State == want {
				t.Logf("%s external run %d", want, run.QueueID)
				return run
			}
			if run.Terminal() {
				t.Fatalf("unexpected state %s for run %d", run.State, run.QueueID)
			}
			time.Sleep(3 * time.Second)
		}
		t.Fatalf("timeout waiting for %s, last state %s, queue %d", want, run.State, run.QueueID)
		return run
	}
	run := poll(start(), "succeeded")
	stopped := start()
	cancel := action(stopped, "cancel", map[string]any{"version": stopped.Version})
	expect(t, cancel, 200)
	poll(stopped, "cancelled")

	log := action(run, "log", map[string]any{})
	expect(t, log, 200)
	if strings.Contains(string(log.body), token) || !strings.Contains(string(log.body), "Build selected commit") {
		t.Fatal("unexpected workflow logs")
	}
	// Read the same public metadata an operator selects in the import form.
	url := fmt.Sprintf("https://api.github.com/repos/%s/actions/runs/%d/artifacts", repo, run.QueueID)
	ctx, done := context.WithTimeout(t.Context(), 20*time.Second)
	defer done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var listing struct {
		Artifacts []struct {
			ID           int64
			Name, Digest string
		}
	}
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&listing) != nil || len(listing.Artifacts) != 1 || listing.Artifacts[0].Name != "release" {
		t.Fatalf("unexpected artifact listing (HTTP %d)", response.StatusCode)
	}
	artifact := listing.Artifacts[0]
	sel := projectsource.Selection{BuildID: run.ID, Repository: repo, RunID: run.QueueID, ArtifactID: artifact.ID, CommitSHA: sha, WorkflowSHA: run.WorkflowSHA, SHA256: strings.TrimPrefix(artifact.Digest, "sha256:")}
	t.Logf("external artifact %d sha256=%s", artifact.ID, sel.SHA256)
	input := projectrelease.SourceImportInput{SourceVersion: 1, IdempotencyKey: uuid.NewString(), Version: "github-live", TargetOS: "linux", TargetArch: "amd64", Selection: sel}
	r := call(t, srv.URL, "POST", base+"/sources/"+source+"/imports", input, owner, origin)
	expect(t, r, 200)
	got := object(t, r)
	if got["sha256"] != sel.SHA256 {
		t.Fatal("import digest mismatch")
	}
	replay := call(t, srv.URL, "POST", base+"/sources/"+source+"/imports", input, owner, origin)
	expect(t, replay, 200)
	if object(t, replay)["id"] != got["id"] {
		t.Fatal("import replay mismatch")
	}
	var count int
	if err := p.QueryRow(t.Context(), "SELECT count(*) FROM release_artifacts WHERE id=$1 AND project_id=$2", got["id"], project).Scan(&count); err != nil || count != 1 {
		t.Fatal("project artifact missing from PostgreSQL", err)
	}
	t.Logf("imported artifact %s and verified idempotent replay", got["id"])
}
