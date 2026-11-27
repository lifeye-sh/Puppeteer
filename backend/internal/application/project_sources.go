package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectsource"
	"strconv"
	"strings"
	"time"
)

func validateProjectSourceEndpoints(endpoints []string) error {
	if len(endpoints) > 32 {
		return fault.Invalid
	}
	seen := map[string]bool{}
	for _, endpoint := range endpoints {
		if seen[endpoint] {
			return fault.Invalid
		}
		seen[endpoint] = true
		c, err := projectsource.NewJenkins(endpoint, "validation", "validation", true)
		if err != nil {
			return fault.Invalid
		}
		c.Close()
	}
	return nil
}

func (a *App) sourceEndpointAllowed(v projectrelease.SourceInput) error {
	if err := projectrelease.ValidateSource(v); err != nil {
		return err
	}
	if v.Kind == "github" {
		return nil
	}
	for _, endpoint := range a.config.ProjectJenkinsEndpoints {
		if endpoint != "" && endpoint == v.Endpoint {
			return nil
		}
	}
	return fault.Denied
}
func (a *App) sourceActor(ctx context.Context, id string) error {
	subject, err := a.identity.Subject(ctx, id)
	if err != nil {
		return err
	}
	if !subject.Enabled {
		return fault.Denied
	}
	return a.allowed(ctx, &subject.User, "project.manage")
}
func (a *App) importProjectSource(ctx context.Context, actor, project, id string, in projectrelease.SourceImportInput, request, ip string) (projectrelease.Artifact, error) {
	service := projectrelease.New(a.db)
	var source projectrelease.Source
	var credential []byte
	var existing *projectrelease.Artifact
	err := a.db.Within(ctx, func(c context.Context) error {
		if err := a.sourceActor(c, actor); err != nil {
			return err
		}
		var e error
		source, e = service.ImportSource(c, actor, project, id, in)
		if e != nil {
			return e
		}
		if e = a.sourceEndpointAllowed(source.SourceInput); e != nil {
			return e
		}
		existing, e = service.ImportedArtifact(c, actor, project, id, in)
		if e != nil || existing != nil {
			return e
		}
		credential, e = service.SourceCredential(c, actor, project, id, in, a.config.VaultKey)
		return e
	})
	defer clear(credential)
	if err != nil {
		return projectrelease.Artifact{}, err
	}
	if existing != nil {
		return *existing, nil
	}
	var client *projectsource.Client
	if source.Kind == "github" {
		client, err = projectsource.NewGitHub(string(credential))
	} else {
		client, err = projectsource.NewJenkins(source.Endpoint, source.Username, string(credential), true)
	}
	if err != nil {
		return projectrelease.Artifact{}, fault.Invalid
	}
	defer client.Close()
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-ticker.C:
				check, end := context.WithTimeout(life, time.Second)
				e := a.db.Within(check, func(c context.Context) error {
					if e := a.sourceActor(c, actor); e != nil {
						return e
					}
					_, e := service.ImportSource(c, actor, project, id, in)
					return e
				})
				end()
				if e != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	material, err := client.Fetch(life, in.Selection)
	if err != nil {
		if current := a.db.Within(ctx, func(c context.Context) error {
			if e := a.sourceActor(c, actor); e != nil {
				return e
			}
			_, e := service.ImportSource(c, actor, project, id, in)
			return e
		}); current != nil {
			return projectrelease.Artifact{}, current
		}
		return projectrelease.Artifact{}, problem(422, "source_artifact_unverified", "无法验证指定构建和制品，请检查构建状态、固定编号、摘要及来源凭据")
	}
	defer clear(material.Data)
	info, err := projectrelease.InspectArtifact(ctx, material.Data)
	if err != nil {
		return projectrelease.Artifact{}, artifactPlatformProblem(err)
	}
	var artifact projectrelease.Artifact
	err = a.db.Within(ctx, func(c context.Context) error {
		if e := a.sourceActor(c, actor); e != nil {
			return e
		}
		if e := a.sourceEndpointAllowed(source.SourceInput); e != nil {
			return e
		}
		var created bool
		var e error
		artifact, created, e = service.CommitImport(c, actor, project, id, in, material, info)
		if e != nil {
			return artifactPlatformProblem(e)
		}
		if !created {
			return nil
		}
		return a.audit.Detail(c, actor, "project.sources.imported", request, ip, map[string]string{"projectId": project, "sourceId": id, "artifactId": artifact.ID, "sha256": artifact.SHA256, "prunedIds": strings.Join(artifact.PrunedIDs,",")})
	})
	return artifact, err
}
func (a *App) routesProjectSources(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	a.routesHostPreparations(h)
	a.routesProjectBuilds(h)
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/sources"
	h("GET "+path+"/{sourceId}/imports", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		page := 1
		if raw := r.URL.Query().Get("page"); raw != "" {
			page, err = strconv.Atoi(raw)
			if err != nil {
				return fault.Invalid
			}
		}
		var out projectrelease.SourceImports
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.SourceImports(ctx, user.ID, r.PathValue("id"), r.PathValue("sourceId"), page)
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.SourceList
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.Sources(ctx, user.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		endpoints := []string{}
		for _, v := range a.config.ProjectJenkinsEndpoints {
			if strings.TrimSpace(v) != "" {
				endpoints = append(endpoints, v)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, struct {
			projectrelease.SourceList
			JenkinsEndpoints []string `json:"jenkinsEndpoints"`
		}{out, endpoints})
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.SourceInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		if err = a.sourceEndpointAllowed(in); err != nil {
			return err
		}
		var out projectrelease.Source
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.CreateSource(ctx, user.ID, r.PathValue("id"), in)
			if e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.sources.created", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "sourceId": out.ID, "kind": out.Kind})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	h("PUT "+path+"/{sourceId}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in struct {
			Version int64 `json:"version"`
			Enabled *bool `json:"enabled"`
		}
		if err = decode(w, r, &in); err != nil {
			return err
		}
		if in.Enabled == nil {
			return fault.Invalid
		}
		var out projectrelease.Source
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.EnableSource(ctx, user.ID, r.PathValue("id"), r.PathValue("sourceId"), in.Version, *in.Enabled)
			if e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.sources.updated", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "sourceId": out.ID})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	h("POST "+path+"/{sourceId}/imports", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.SourceImportInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
		}
		defer release()
		out, err := a.importProjectSource(r.Context(), user.ID, r.PathValue("id"), r.PathValue("sourceId"), in, requestID(r), sourceIP(r))
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
}
