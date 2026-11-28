package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"strconv"
)

func (a *App) routesProjectVersions(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/versions"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.ReleaseVersions
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.ReleaseVersions(ctx, user.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("GET "+path+"/{versionId}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.ReleaseVersionDetail
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.ReleaseVersion(ctx, user.ID, r.PathValue("id"), r.PathValue("versionId"))
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.ReleaseVersionInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
		}
		defer release()
		var out projectrelease.ReleaseVersionDetail
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.CreateReleaseVersion(ctx, user.ID, r.PathValue("id"), in)
			if e != nil {
				return artifactPlatformProblem(e)
			}
			return a.audit.Detail(ctx, user.ID, "project.versions.created", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "versionId": out.ID, "manifestSha256": out.ManifestSHA256, "itemCount": strconv.Itoa(out.ItemCount)})
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("DELETE "+path+"/{versionId}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			if e := service.DeleteReleaseVersion(ctx, user.ID, r.PathValue("id"), r.PathValue("versionId")); e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.versions.deleted", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "versionId": r.PathValue("versionId")})
		})
		if err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	})
}
