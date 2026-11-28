package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
)

func (a *App) routesProjectServiceRollback(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	s := projectrelease.New(a.db)
	for _, route := range []string{"service-runs", "windows-runs"} {
		path := "/api/projects/{id}/" + route + "/{runId}/rollback-plan"
		preview, prepare, action := s.ServiceRollbackPreview, s.PrepareServiceRollback, "project.services.rollback_prepared"
		if route == "windows-runs" {
			preview, prepare, action = s.WindowsRollbackPreview, s.PrepareWindowsRollback, "project.windows.rollback_prepared"
		}
		h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
			u, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			var out projectrelease.ServiceRollbackInfo
			e = a.db.Within(r.Context(), func(c context.Context) error {
				var e error
				out, e = preview(c, u.ID, r.PathValue("id"), r.PathValue("runId"), func(c context.Context, id string) error {
					_, e := a.projectTargetAsset(c, u, id, sourceIP(r))
					return e
				})
				return e
			})
			if e != nil {
				return e
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, out)
			return nil
		})
		h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
			u, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			var in projectrelease.ServiceRollbackInput
			if e = decode(w, r, &in); e != nil {
				return e
			}
			release, ok := a.tryHeavy()
			if !ok {
				return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
			}
			defer release()
			var out projectPlanView
			e = a.db.Within(r.Context(), func(c context.Context) error {
				if e := a.sourceActor(c, u.ID); e != nil {
					return e
				}
				plan, created, e := prepare(c, u.ID, r.PathValue("id"), r.PathValue("runId"), in, func(c context.Context, id string) error {
					_, e := a.projectTargetAsset(c, u, id, sourceIP(r))
					return e
				})
				if e != nil {
					return artifactPlatformProblem(e)
				}
				if created {
					if e = a.audit.Detail(c, u.ID, action, requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "sourceRunId": r.PathValue("runId"), "planId": plan.ID, "snapshotSha256": plan.SnapshotSHA256}); e != nil {
						return e
					}
				}
				out, e = a.projectPlanView(c, u, sourceIP(r), plan)
				return e
			})
			if e != nil {
				return e
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, out)
			return nil
		})
	}
}
