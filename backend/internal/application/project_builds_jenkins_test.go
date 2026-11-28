package application

import (
	"encoding/json"
	"github.com/google/uuid"
	"os"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectsource"
	"strings"
	"testing"
	"time"
)

func decodeTest(t *testing.T, b []byte, out any) {
	t.Helper()
	if e := json.Unmarshal(b, out); e != nil {
		t.Fatal(e)
	}
}

func TestProjectJenkinsBuildEndToEnd(t *testing.T) {
	token := os.Getenv("NT_PDR_JENKINS_TOKEN")
	sha := os.Getenv("NT_PDR_JENKINS_SHA256")
	if token == "" || sha == "" {
		t.Skip("isolated Jenkins fixture required")
	}
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	project, _ := targetFixture(t, srv, owner, "jenkins-build-real")
	cfg := configProject(t, srv.URL, owner, project)
	component := cfg["components"].([]any)[0].(map[string]any)["id"].(string)
	a.config.ProjectJenkinsEndpoints = []string{"http://jenkins-real:8080"}
	base := "/api/projects/" + project
	r := call(t, srv.URL, "POST", base+"/secrets", projectrelease.SecretInput{Name: "JENKINS_BUILD", Value: token}, owner, origin)
	expect(t, r, 200)
	secret := object(t, r)["id"].(string)
	create := func(job string) string {
		t.Helper()
		input := projectrelease.SourceInput{Name: job, ComponentID: component, Kind: "jenkins", Endpoint: "http://jenkins-real:8080", Job: job, Username: "pdr-lab", SecretID: secret, SecretVersion: 1}
		r := call(t, srv.URL, "POST", base+"/sources", input, owner, origin)
		expect(t, r, 200)
		return object(t, r)["id"].(string)
	}
	start := func(source string) projectrelease.BuildRun {
		t.Helper()
		input := projectrelease.BuildInput{SourceVersion: 1, IdempotencyKey: uuid.NewString()}
		path := base + "/sources/" + source + "/builds"
		r := call(t, srv.URL, "POST", path, input, owner, origin)
		expect(t, r, 200)
		var run projectrelease.BuildRun
		decodeTest(t, r.body, &run)
		repeat := call(t, srv.URL, "POST", path, input, owner, origin)
		expect(t, repeat, 200)
		if object(t, repeat)["id"] != run.ID {
			t.Fatal("real Jenkins idempotency")
		}
		return run
	}
	poll := func(run projectrelease.BuildRun, want string) projectrelease.BuildRun {
		t.Helper()
		deadline := time.Now().Add(50 * time.Second)
		for time.Now().Before(deadline) {
			r := call(t, srv.URL, "POST", base+"/build-runs/"+run.ID+"/refresh", map[string]any{}, owner, origin)
			expect(t, r, 200)
			decodeTest(t, r.body, &run)
			if run.State == want {
				return run
			}
			if run.Terminal() {
				t.Fatalf("unexpected Jenkins state %s", run.State)
			}
			time.Sleep(300 * time.Millisecond)
		}
		t.Fatalf("Jenkins state timeout: %s", run.State)
		return run
	}
	source := create("pdr-sample")
	run := poll(start(source), "succeeded")
	r = call(t, srv.URL, "POST", base+"/build-runs/"+run.ID+"/log", map[string]any{}, owner, origin)
	expect(t, r, 200)
	if strings.Contains(string(r.body), token) {
		t.Fatal("Jenkins credential leaked")
	}
	in := projectrelease.SourceImportInput{SourceVersion: 1, IdempotencyKey: uuid.NewString(), Version: "built-v1", TargetOS: "linux", TargetArch: "amd64", Selection: projectsource.Selection{Job: "pdr-sample", RunID: run.Number, ArtifactPath: "app.zip", SHA256: sha}}
	r = call(t, srv.URL, "POST", base+"/sources/"+source+"/imports", in, owner, origin)
	expect(t, r, 200)
	if object(t, r)["sha256"] != sha {
		t.Fatal("build artifact binding")
	}
	cancelSource := create("pdr-cancellable")
	cancelRun := poll(start(cancelSource), "running")
	r = call(t, srv.URL, "POST", base+"/build-runs/"+cancelRun.ID+"/cancel", map[string]any{"version": cancelRun.Version}, owner, origin)
	expect(t, r, 200)
	decodeTest(t, r.body, &cancelRun)
	poll(cancelRun, "cancelled")
	t.Logf("real Jenkins build %d imported; build %d cancellation verified", run.Number, cancelRun.Number)
}
