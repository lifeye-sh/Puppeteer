package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
)

func (a *App) routesProjectTemplates(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/units/{unitId}/runtime-templates"
	h("GET "+path+"/versions", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var versions []projectrelease.TemplateVersion
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			versions, e = service.TemplateVersions(ctx, u.ID, r.PathValue("id"), r.PathValue("unitId"))
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, versions)
		return nil
	})
	h("POST "+path+"/versions", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var input projectrelease.TemplateVersionInput
		if err = decode(w, r, &input); err != nil {
			return err
		}
		project, unit := r.PathValue("id"), r.PathValue("unitId")
		var version projectrelease.TemplateVersion
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			var created bool
			version, created, e = service.PinTemplateVersion(ctx, u.ID, project, unit, input)
			if e != nil || !created {
				return e
			}
			return a.audit.Detail(ctx, u.ID, "project.templates.version_pinned", requestID(r), sourceIP(r), map[string]string{"projectId": project, "unitId": unit, "sha256": version.SHA256})
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, version)
		return nil
	})
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var out projectrelease.RuntimeTemplates
		e = a.db.Within(r.Context(), func(ctx context.Context) error {
			var err error
			out, err = service.RuntimeTemplates(ctx, u.ID, r.PathValue("id"), r.PathValue("unitId"))
			return err
		})
		if e != nil {
			return e
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("POST "+path+"/preview", func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var in projectrelease.RuntimeTemplateInput
		if e = decode(w, r, &in); e != nil {
			return e
		}
		var out projectrelease.RuntimeTemplatePreview
		e = a.db.Within(r.Context(), func(ctx context.Context) error {
			var err error
			out, err = service.PreviewRuntimeTemplate(ctx, u.ID, r.PathValue("id"), r.PathValue("unitId"), in)
			return err
		})
		if e != nil {
			return e
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
}
