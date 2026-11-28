package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectsource"
	"strconv"
	"time"
)

func (a *App) buildAudit(ctx context.Context, actor, project, id, action, request, ip string) error {
	return a.audit.Detail(ctx, actor, "project.builds."+action, request, ip, map[string]string{"projectId": project, "runId": id})
}

type buildConnector interface {
	Close()
	CheckBuildJob(context.Context, string) error
	StartBuild(context.Context, string, string) (int64, error)
	ObserveBuild(context.Context, string, string, int64, int64) (projectsource.BuildStatus, error)
	CancelBuild(context.Context, string, string, int64, int64) error
	BuildLog(context.Context, string, string, int64, int64) (projectsource.BuildLog, error)
}

func projectBuildConnector(source projectrelease.Source, secret []byte, commit, workflowSHA string) (buildConnector, error) {
	if source.Kind == "github" {
		return projectsource.NewGitHubBuild(source.Repository, source.WorkflowFile, source.WorkflowTag, commit, workflowSHA, string(secret))
	}
	if source.Kind != "jenkins" || commit != "" || workflowSHA != "" {
		return nil, fault.Invalid
	}
	return projectsource.NewJenkins(source.Endpoint, source.Username, string(secret), true)
}

func (a *App) startProjectBuild(ctx context.Context, actor, project, sourceID string, in projectrelease.BuildInput, request, ip string) (projectrelease.BuildRun, error) {
	s := projectrelease.New(a.db)
	var source projectrelease.Source
	var secret []byte
	var existing *projectrelease.BuildRun
	check := func(c context.Context) error {
		return a.db.Within(c, func(tx context.Context) error {
			if e := a.sourceActor(tx, actor); e != nil {
				return e
			}
			v, e := s.BuildSource(tx, actor, project, sourceID, in.SourceVersion)
			if e != nil {
				return e
			}
			return a.sourceEndpointAllowed(v.SourceInput)
		})
	}
	e := a.db.Within(ctx, func(c context.Context) error {
		if e := a.sourceActor(c, actor); e != nil {
			return e
		}
		var e error
		existing, e = s.ExistingBuild(c, actor, project, sourceID, in)
		if e != nil || existing != nil {
			return e
		}
		source, e = s.BuildSource(c, actor, project, sourceID, in.SourceVersion)
		if e != nil {
			return e
		}
		if e = a.sourceEndpointAllowed(source.SourceInput); e != nil {
			return e
		}
		secret, e = s.PrepareBuildCredential(c, actor, project, sourceID, in.SourceVersion, a.config.VaultKey)
		return e
	})
	defer clear(secret)
	if e != nil {
		return projectrelease.BuildRun{}, e
	}
	if existing != nil {
		return *existing, nil
	}
	client, e := projectBuildConnector(source, secret, in.CommitSHA, "")
	if e != nil {
		return projectrelease.BuildRun{}, fault.Invalid
	}
	defer client.Close()
	life, done := a.guardedNetworkLife(ctx, check)
	defer done()
	if e = client.CheckBuildJob(life, source.Job); e != nil {
		if source.Kind == "github" {
			return projectrelease.BuildRun{}, problem(422, "workflow_unavailable", "无法验证提交、不可变工作流标签或固定构建模板")
		}
		return projectrelease.BuildRun{}, problem(422, "build_job_unavailable", "Jenkins 任务不可构建或未声明 NT_RELEASE_REQUEST 字符串参数")
	}
	var workflowSHA string
	if gh, ok := client.(*projectsource.GitHubBuild); ok {
		workflowSHA = gh.WorkflowSHA
	}
	var out projectrelease.BuildRun
	var created bool
	e = a.db.Within(life, func(c context.Context) error {
		if e := a.sourceActor(c, actor); e != nil {
			return e
		}
		var e error
		out, created, e = s.BeginBuild(c, actor, project, sourceID, in, workflowSHA)
		if e != nil || !created {
			return e
		}
		return a.buildAudit(c, actor, project, out.ID, "submitted", request, ip)
	})
	if e != nil || !created {
		return out, e
	}
	queue := int64(0)
	rejected := false
	if check(life) == nil {
		queue, e = client.StartBuild(life, source.Job, out.ID)
		if e != nil {
			rejected = errors.Is(e, projectsource.ErrBuildRejected)
			queue = 0
		}
	}
	// The HTTP client may disappear after Jenkins receives the POST. Bookkeeping
	// uses a fresh bounded context and never repeats the remote operation.
	c, end := context.WithTimeout(context.Background(), 5*time.Second)
	defer end()
	e = a.db.Within(c, func(tx context.Context) error {
		var changed bool
		var err error
		if rejected {
			out, changed, err = s.RejectGitHubDispatch(tx, project, out.ID)
		} else {
			out, changed, err = s.RecordBuildDispatch(tx, project, out.ID, queue)
		}
		if err != nil || !changed {
			return err
		}
		return a.buildAudit(tx, actor, project, out.ID, "dispatch_recorded", request, ip)
	})
	return out, e
}
func (a *App) manageProjectBuild(ctx context.Context, actor, project, id, action string, version int64, request, ip string) (projectrelease.BuildRun, *projectsource.BuildLog, error) {
	s := projectrelease.New(a.db)
	var run projectrelease.BuildRun
	var source projectrelease.Source
	var secret []byte
	check := func(c context.Context) error {
		return a.db.Within(c, func(tx context.Context) error {
			if e := a.sourceActor(tx, actor); e != nil {
				return e
			}
			_, v, e := s.BuildAccess(tx, actor, project, id)
			if e != nil {
				return e
			}
			return a.sourceEndpointAllowed(v.SourceInput)
		})
	}
	e := a.db.Within(ctx, func(c context.Context) error {
		if e := a.sourceActor(c, actor); e != nil {
			return e
		}
		var e error
		run, source, e = s.BuildAccess(c, actor, project, id)
		if e != nil {
			return e
		}
		if e = a.sourceEndpointAllowed(source.SourceInput); e != nil {
			return e
		}
		if action == "cancel" {
			run, e = s.RequestBuildCancel(c, actor, project, id, version)
			if e != nil {
				return e
			}
			if e = a.buildAudit(c, actor, project, id, "cancel_requested", request, ip); e != nil {
				return e
			}
		}
		secret, e = s.BuildCredential(c, actor, project, id, a.config.VaultKey)
		return e
	})
	defer clear(secret)
	if e != nil {
		return run, nil, e
	}
	client, e := projectBuildConnector(source, secret, run.CommitSHA, run.WorkflowSHA)
	if e != nil {
		return run, nil, fault.Invalid
	}
	if gh, ok := client.(*projectsource.GitHubBuild); ok {
		gh.SubmittedAt = run.CreatedAt
	}
	defer client.Close()
	life, done := a.guardedNetworkLife(ctx, check)
	defer done()
	if e = check(life); e != nil {
		return run, nil, e
	}
	if action == "log" {
		log, e := client.BuildLog(life, source.Job, id, run.QueueID, run.Number)
		if e != nil {
			return run, nil, problem(422, "build_log_unavailable", "无法核对或读取该构建日志")
		}
		e = a.db.Within(life, func(c context.Context) error {
			if e := a.sourceActor(c, actor); e != nil {
				return e
			}
			_, v, e := s.BuildAccess(c, actor, project, id)
			if e != nil {
				return e
			}
			if e = a.sourceEndpointAllowed(v.SourceInput); e != nil {
				return e
			}
			return a.buildAudit(c, actor, project, id, "log_viewed", request, ip)
		})
		if e != nil {
			return run, nil, e
		}
		return run, &log, nil
	}
	if run.Terminal() {
		return run, nil, nil
	}
	if action == "cancel" {
		if e = client.CancelBuild(life, source.Job, id, run.QueueID, run.Number); e != nil {
			return run, nil, problem(422, "build_cancel_unconfirmed", "取消请求已记录，尚待构建平台确认；请核实构建状态")
		}
	}
	status, err := client.ObserveBuild(life, source.Job, id, run.QueueID, run.Number)
	if err != nil {
		status = projectsource.BuildStatus{State: "unknown", QueueID: run.QueueID, Number: run.Number}
	}
	e = a.db.Within(ctx, func(c context.Context) error {
		if e := a.sourceActor(c, actor); e != nil {
			return e
		}
		var changed bool
		var e error
		run, changed, e = s.CommitBuildObservation(c, actor, project, id, run.Version, status)
		if e != nil || !changed {
			return e
		}
		return a.buildAudit(c, actor, project, id, "observed", request, ip)
	})
	return run, nil, e
}
func (a *App) routesProjectBuilds(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	s := projectrelease.New(a.db)
	base := "/api/projects/{id}/sources/{sourceId}/builds"
	h("GET "+base, func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		page := 1
		if raw := r.URL.Query().Get("page"); raw != "" {
			page, e = strconv.Atoi(raw)
			if e != nil {
				return fault.Invalid
			}
		}
		var out projectrelease.BuildList
		e = a.db.Within(r.Context(), func(c context.Context) error {
			var e error
			out, e = s.BuildRuns(c, u.ID, r.PathValue("id"), r.PathValue("sourceId"), page)
			return e
		})
		if e != nil {
			return e
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("POST "+base, func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var in projectrelease.BuildInput
		if e = decode(w, r, &in); e != nil {
			return e
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "build_busy", "构建连接繁忙，请稍后重试")
		}
		defer release()
		out, e := a.startProjectBuild(r.Context(), u.ID, r.PathValue("id"), r.PathValue("sourceId"), in, requestID(r), sourceIP(r))
		if e != nil {
			return e
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	for _, action := range []string{"refresh", "cancel", "log"} {
		h("POST /api/projects/{id}/build-runs/{runId}/"+action, func(w http.ResponseWriter, r *http.Request) error {
			u, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			var in struct {
				Version int64 `json:"version"`
			}
			if action == "cancel" {
				e = decode(w, r, &in)
			} else {
				var empty struct{}
				e = decode(w, r, &empty)
			}
			if e != nil {
				return e
			}
			release, ok := a.tryHeavy()
			if !ok {
				return problem(429, "build_busy", "构建连接繁忙，请稍后重试")
			}
			defer release()
			out, log, e := a.manageProjectBuild(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), action, in.Version, requestID(r), sourceIP(r))
			if e != nil {
				return e
			}
			w.Header().Set("Cache-Control", "no-store")
			if log != nil {
				writeJSON(w, 200, log)
			} else {
				writeJSON(w, 200, out)
			}
			return nil
		})
	}
}
