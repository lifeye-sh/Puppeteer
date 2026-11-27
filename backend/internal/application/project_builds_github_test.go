package application

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/projectsource"
)

func TestProjectGitHubBuildPreservesPinnedInputs(t *testing.T) {
	_, a, srv := r02Server(t, false)
	owner := loginAs(t, srv, "accept-admin")
	project, _ := targetFixture(t, srv, owner, "github-pins")
	component := configProject(t, srv.URL, owner, project)["components"].([]any)[0].(map[string]any)["id"].(string)
	base := "/api/projects/" + project
	secret := postID(t, srv, base+"/secrets", projectrelease.SecretInput{Name: "WORKFLOW_TOKEN", Value: "fixture"}, owner)
	source := postID(t, srv, base+"/sources", projectrelease.SourceInput{Name: "fixed workflow", ComponentID: component, Kind: "github", Repository: "team/application", Endpoint: "https://api.github.com", WorkflowFile: "nt-release.yml", WorkflowTag: "builder-v1", SecretID: secret, SecretVersion: 1}, owner)
	var actor string
	ctx := context.Background()
	if err := a.db.Row(ctx, "SELECT owner_id FROM release_projects WHERE id=$1", project).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	s := projectrelease.New(a.db)
	in := projectrelease.BuildInput{SourceVersion: 1, IdempotencyKey: uuid.NewString(), CommitSHA: strings.Repeat("a", 40)}
	workflow := strings.Repeat("b", 40)
	var run projectrelease.BuildRun
	if e := a.db.Within(ctx, func(tx context.Context) error {
		var e error
		run, _, e = s.BeginBuild(tx, actor, project, source, in, workflow)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if run.CommitSHA != in.CommitSHA || run.WorkflowSHA != workflow {
		t.Fatal("missing commit evidence")
	}
	expect(t, call(t, srv.URL, "POST", base+"/sources/"+source+"/builds", in, owner, origin), 200)
	changed := in
	changed.CommitSHA = strings.Repeat("d", 40)
	expect(t, call(t, srv.URL, "POST", base+"/sources/"+source+"/builds", changed, owner, origin), 409)
	if e := a.db.Within(ctx, func(tx context.Context) error {
		var e error
		run, _, e = s.RecordBuildDispatch(tx, project, run.ID, 42)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if e := a.db.Within(ctx, func(tx context.Context) error {
		var e error
		run, _, e = s.CommitBuildObservation(tx, actor, project, run.ID, run.Version, projectsource.BuildStatus{State: "succeeded", QueueID: 42, Number: 42})
		return e
	}); e != nil {
		t.Fatal(e)
	}
	sel := projectsource.Selection{Repository: "team/application", RunID: 42, BuildID: run.ID, WorkflowSHA: workflow, CommitSHA: run.CommitSHA, ArtifactID: 18, SHA256: strings.Repeat("e", 64)}
	check := func(sel projectsource.Selection) error {
		return a.db.Within(ctx, func(tx context.Context) error {
			_, e := s.ImportSource(tx, actor, project, source, projectrelease.SourceImportInput{Version: "v1", SourceVersion: 1, IdempotencyKey: uuid.NewString(), TargetOS: "linux", TargetArch: "amd64", Selection: sel})
			return e
		})
	}
	if e := check(sel); e != nil {
		t.Fatal(e)
	}
	sel.CommitSHA = workflow
	if e := check(sel); e == nil {
		t.Fatal("accepted workflow revision as source")
	}
	in.IdempotencyKey = uuid.NewString()
	if e := a.db.Within(ctx, func(tx context.Context) error {
		run, _, err := s.BeginBuild(tx, actor, project, source, in, workflow)
		if err != nil {
			return err
		}
		rejected, changed, err := s.RejectGitHubDispatch(tx, project, run.ID)
		if err != nil {
			return err
		}
		if !changed || rejected.State != "rejected" || rejected.QueueID != 0 {
			t.Fatal(rejected)
		}
		in.IdempotencyKey = uuid.NewString()
		_, _, err = s.BeginBuild(tx, actor, project, source, in, workflow)
		return err
	}); e != nil {
		t.Fatal(e)
	}
}
