package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"strconv"
)

func (a *App) routesProjectUnitArtifact(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/units/{unitId}/artifact"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.UnitArtifact
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.UnitArtifact(ctx, user.ID, r.PathValue("id"), r.PathValue("unitId"))
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	for _, method := range []string{"PUT", "DELETE"} {
		h(method+" "+path, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var in projectrelease.UnitArtifactInput
			clear := r.Method == "DELETE"
			if clear {
				in.Version, err = strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
				if err != nil {
					return fault.Invalid
				}
			} else {
				if err = decode(w, r, &in); err != nil {
					return err
				}
				release, ok := a.tryHeavy()
				if !ok {
					return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
				}
				defer release()
			}
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				if e := service.SaveUnitArtifact(ctx, user.ID, r.PathValue("id"), r.PathValue("unitId"), in, clear); e != nil {
					return artifactPlatformProblem(e)
				}
				action := "selected"
				if clear {
					action = "cleared"
				}
				return a.audit.Detail(ctx, user.ID, "project.unit-artifact."+action, requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "unitId": r.PathValue("unitId"), "artifactId": in.ArtifactID, "sha256": in.SHA256, "version": strconv.FormatInt(in.Version+1, 10)})
			})
			if err != nil {
				return err
			}
			w.WriteHeader(204)
			return nil
		})
	}
}
