package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

func (a *App) routesProjectRelease(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	a.routesProjectDesktopSessions(h)
	a.routesProjectDesktopBatches(h)
	a.routesProjectTraffic(h)
	a.routesProjectKubernetes(h)
	a.routesProjectWindowsContainers(h)
	a.routesProjectAIRepairs(h)
	a.routesProjectConfiguration(h)
	a.routesProjectTargets(h)
	a.routesProjectMembers(h)
	a.routesProjectEnvironmentPolicy(h)
	a.routesProjectReviews(h)
	a.routesProjectFileRuns(h)
	a.routesProjectServiceRuns(h)
	a.routesProjectWindowsPlan(h)
	service := projectrelease.New(a.db)
	h("GET /api/projects", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		page, err := taskPage(r)
		if err != nil {
			return err
		}
		status := r.URL.Query().Get("status")
		if status == "" {
			status = "active"
		}
		result, err := service.List(r.Context(), user.ID, status, r.URL.Query().Get("search"), page)
		if err != nil {
			return err
		}
		writeJSON(w, 200, result)
		return nil
	})
	h("GET /api/projects/{id}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		result, err := service.Get(r.Context(), user.ID, r.PathValue("id"))
		if err != nil {
			return err
		}
		writeJSON(w, 200, result)
		return nil
	})
	for _, method := range []string{"POST", "PUT"} {
		path := " /api/projects"
		if method == "PUT" {
			path += "/{id}"
		}
		h(method+path, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var in projectrelease.ProjectInput
			if err = decode(w, r, &in); err != nil {
				return err
			}
			var result projectrelease.Project
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				var e error
				action := "project.created"
				if r.Method == "POST" {
					result, e = service.Create(ctx, user.ID, in)
				} else {
					action = "project.updated"
					result, e = service.Update(ctx, user.ID, r.PathValue("id"), in)
				}
				if e != nil {
					return e
				}
				return a.audit.Detail(ctx, user.ID, action, requestID(r), sourceIP(r), map[string]string{"id": result.ID})
			})
			if err != nil {
				return err
			}
			writeJSON(w, 200, result)
			return nil
		})
	}
	h("POST /api/projects/{id}/archive", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in struct {
			Version  int64 `json:"version"`
			Archived *bool `json:"archived"`
		}
		if err = decode(w, r, &in); err != nil {
			return err
		}
		var result projectrelease.Project
		if in.Archived == nil {
			return fault.Invalid
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			result, e = service.SetArchived(ctx, user.ID, r.PathValue("id"), in.Version, *in.Archived)
			if e != nil {
				return e
			}
			action := "project.restored"
			if *in.Archived {
				action = "project.archived"
			}
			return a.audit.Detail(ctx, user.ID, action, requestID(r), sourceIP(r), map[string]string{"id": result.ID})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, result)
		return nil
	})
}
