package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
)

func artifactPlatformProblem(err error) error {
	var mismatch *projectrelease.PlatformMismatchError
	if errors.As(err, &mismatch) {
		return problem(422, "artifact_platform_conflict", mismatch.Error())
	}
	return err
}
func (a *App) routesProjectArtifactInspection(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	h("POST /api/projects/{id}/artifacts/{artifactId}/inspect", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var input struct{}
		if err = decode(w, r, &input); err != nil {
			return err
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
		}
		defer release()
		var out projectrelease.Artifact
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.InspectStoredArtifact(ctx, user.ID, r.PathValue("id"), r.PathValue("artifactId"))
			if e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.artifacts.inspected", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "id": out.ID, "sha256": out.SHA256, "status": out.PlatformReport.Status})
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
}
