package projectsource

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitHubFixedBuildLifecycle(t *testing.T) {
	ctx := context.Background()
	sourceSHA, workflowSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const id = "74a71374-d36d-4caa-9c20-32bdc6305cdb"
	mode := ""
	submits, cancels := 0, 0
	repo := map[string]any{"id": 4, "full_name": "team/app"}
	run := map[string]any{"id": 17, "run_attempt": 1, "path": ".github/workflows/nt-release.yml", "head_sha": workflowSHA, "event": "workflow_dispatch", "repository": repo, "head_repository": repo, "display_title": runTitle(id, sourceSHA), "status": "in_progress"}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
			t.Error("incorrect credentials or API version")
			w.WriteHeader(403)
			return
		}
		write := func(v any) {
			if err := json.NewEncoder(w).Encode(v); err != nil {
				t.Error(err)
			}
		}
		switch strings.TrimPrefix(r.URL.Path, "/repos/team/app") {
		case "/releases/tags/builder":
			write(map[string]any{"immutable": mode != "mutable", "tag_name": "builder"})
		case "/git/ref/tags/builder":
			write(map[string]any{"ref": "refs/tags/builder", "object": map[string]string{"type": "commit", "sha": workflowSHA}})
		case "/git/ref/heads/builder":
			if mode == "ambiguous" {
				w.WriteHeader(200)
			} else {
				w.WriteHeader(404)
			}
		case "/git/commits/" + sourceSHA:
			write(map[string]string{"sha": sourceSHA})
		case "/contents/.github/workflows/nt-release.yml":
			if r.URL.Query().Get("ref") != workflowSHA {
				t.Error("template read from moving ref")
			}
			body := releaseWorkflow
			if mode == "tamper" {
				body += "\nenv: {}\n"
			}
			write(map[string]string{"type": "file", "path": ".github/workflows/nt-release.yml", "content": base64.StdEncoding.EncodeToString([]byte(body)), "encoding": "base64"})
		case "/actions/workflows/nt-release.yml/dispatches":
			if r.Method != "POST" {
				t.Error("not a dispatch")
			}
			var in struct {
				Ref    string
				Inputs map[string]string
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Ref != "builder" || in.Inputs["nt_request"] != id || in.Inputs["commit_sha"] != sourceSHA {
				t.Error("dispatch failed to pin inputs")
			}
			if mode == "reject" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			if mode == "uncertain" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			submits++
			fmt.Fprint(w, `{"workflow_run_id":17}`)
		case "/actions/workflows/nt-release.yml/runs":
			if r.URL.Query().Get("head_sha") != workflowSHA || r.URL.Query().Get("event") != "workflow_dispatch" {
				t.Error("unscoped recovery")
			}
			write(map[string]any{"total_count": 1, "workflow_runs": []any{run}})
		case "/actions/runs/17":
			write(run)
		case "/actions/runs/17/cancel":
			if r.Method != "POST" {
				t.Error("not POST")
			}
			cancels++
			w.WriteHeader(202)
		default:
			t.Error("unexpected route", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer fixture.Close()
	client, e := newClient(fixture.URL, "github", "", "token", true)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	g := GitHubBuild{Client: client, repo: "team/app", file: "nt-release.yml", tag: "builder", commit: sourceSHA}
	for _, m := range []string{"mutable", "ambiguous", "tamper"} {
		mode = m
		if g.CheckBuildJob(ctx, "") == nil {
			t.Fatal("unsafe preflight", m)
		}
	}
	mode = ""
	if err := g.CheckBuildJob(ctx, ""); err != nil || g.WorkflowSHA != workflowSHA {
		t.Fatal("preflight", err)
	}
	q, e := g.StartBuild(ctx, "", id)
	if e != nil || q != 17 {
		t.Fatal(q, e)
	}
	st, e := g.ObserveBuild(ctx, "", id, 0, 0)
	if e != nil || st.Number != 17 || st.State != "running" || submits != 1 {
		t.Fatal("recovery", st, e)
	}
	mode = "reject"
	if _, err := g.StartBuild(ctx, "", id); !errors.Is(err, ErrBuildRejected) {
		t.Fatal("definite rejection", err)
	}
	mode = "uncertain"
	if _, err := g.StartBuild(ctx, "", id); err == nil || errors.Is(err, ErrBuildRejected) {
		t.Fatal("ambiguous dispatch", err)
	}
	mode = ""
	run["run_attempt"] = 2
	if g.CancelBuild(ctx, "", id, q, 17) == nil || cancels != 0 {
		t.Fatal("cancelled later run attempt")
	}
	run["run_attempt"] = 1
	run["head_sha"] = sourceSHA
	if _, e = g.ObserveBuild(ctx, "", id, q, 17); e == nil {
		t.Fatal("accepted unbound workflow revision")
	}
	run["head_sha"] = workflowSHA
	if e = g.CancelBuild(ctx, "", id, q, 17); e != nil || cancels != 1 {
		t.Fatal("cancel", e)
	}
	run["status"] = "completed"
	run["conclusion"] = "success"
	if v, e := g.ObserveBuild(ctx, "", id, q, 17); e != nil || v.State != "succeeded" {
		t.Fatal(v, e)
	}
}

func TestGitHubManagedArtifactBindsSourceAndWorkflow(t *testing.T) {
	body, sha := sample(t)
	const id = "74a71374-d36d-4caa-9c20-32bdc6305cdb"
	code, workflow := strings.Repeat("a", 40), strings.Repeat("b", 40)
	s := Selection{BuildID: id, WorkflowSHA: workflow, CommitSHA: code, Repository: "team/app", RunID: 17, ArtifactID: 22, SHA256: sha}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/team/app/actions/runs/17":
			fmt.Fprintf(w, `{"id":17,"display_title":%q,"event":"workflow_dispatch","run_attempt":1,"head_sha":%q,"status":"completed","conclusion":"success","repository":{"id":4,"full_name":"team/app"},"head_repository":{"id":4}}`, runTitle(id, code), workflow)
		case "/repos/team/app/actions/artifacts/22":
			fmt.Fprintf(w, `{"id":22,"digest":%q,"expired":false,"size_in_bytes":%d,"workflow_run":{"id":17,"repository_id":4,"head_repository_id":4,"head_sha":%q}}`, "sha256:"+sha, len(body), workflow)
		case "/repos/team/app/actions/artifacts/22/zip":
			w.Write(body)
		default:
			w.WriteHeader(404)
		}
	}))
	defer fixture.Close()
	c, e := newClient(fixture.URL, "github", "", "token", true)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e := c.Fetch(context.Background(), s); e != nil {
		t.Fatal(e)
	}
	s.CommitSHA = workflow
	if _, e := c.Fetch(context.Background(), s); e == nil {
		t.Fatal("accepted substituted source")
	}
	s.BuildID = ""
	s.WorkflowSHA = ""
	if _, e := c.Fetch(context.Background(), s); e == nil {
		t.Fatal("accepted managed run as a direct import")
	}
}
