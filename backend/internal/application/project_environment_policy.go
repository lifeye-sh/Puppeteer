package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
)

func (a *App) routesProjectEnvironmentPolicy(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	for _, method := range []string{"GET", "PUT"} {
		h(method+" /api/projects/{id}/environments/{environmentId}/access-policy", func(w http.ResponseWriter, r *http.Request) error {
			actor, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var in projectrelease.EnvironmentPolicyInput
			if r.Method == "PUT" {
				if err = decode(w, r, &in); err != nil {
					return err
				}
			}
			var out projectrelease.EnvironmentAccess
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				if r.Method == "PUT" {
					if e := service.SaveEnvironmentPolicy(ctx, actor.ID, r.PathValue("id"), r.PathValue("environmentId"), in); e != nil {
						return e
					}
					if e := a.audit.Detail(ctx, actor.ID, "project.environment-policy.updated", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "environmentId": r.PathValue("environmentId")}); e != nil {
						return e
					}
				}
				var e error
				out, e = service.EnvironmentAccess(ctx, actor.ID, r.PathValue("id"), r.PathValue("environmentId"))
				return e
			})
			if err != nil {
				return err
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, out)
			return nil
		})
	}
}
