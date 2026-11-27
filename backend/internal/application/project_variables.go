package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"strconv"
)

func (a *App) routesProjectVariables(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	h("GET /api/projects/{id}/secrets/{secretId}/references", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Cache-Control", "no-store")
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var refs []projectrelease.SecretReference
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			refs, e = service.SecretReferences(ctx, user.ID, r.PathValue("id"), r.PathValue("secretId"))
			return e
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"items": refs})
		return nil
	})
	for _, path := range []string{"/api/projects/{id}/secrets/generate", "/api/projects/{id}/secrets/{secretId}/generate"} {
		h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
			w.Header().Set("Cache-Control", "no-store")
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var input projectrelease.GenerateSecretInput
			if err = decode(w, r, &input); err != nil {
				return err
			}
			project, id := r.PathValue("id"), r.PathValue("secretId")
			var result projectrelease.GeneratedSecret
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				var e error
				result, e = service.GenerateSecret(ctx, user.ID, project, id, input, a.config.VaultKey)
				if e != nil || result.Replayed {
					return e
				}
				action := "created"
				if id != "" {
					action = "rotated"
				}
				return a.audit.Detail(ctx, user.ID, "project.secrets."+action, requestID(r), sourceIP(r),
					map[string]string{"projectId": project, "id": result.Secret.ID, "purpose": result.Secret.Purpose, "version": strconv.FormatInt(result.Secret.Version, 10)})
			})
			if err != nil {
				return err
			}
			writeJSON(w, 200, result)
			return nil
		})
	}
	for _, kind := range []string{"secrets", "variables"} {
		path := "/api/projects/{id}/secrets"
		if kind == "variables" {
			path = "/api/projects/{id}/environments/{environmentId}/variables"
		}
		h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var result any
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				var e error
				if kind == "secrets" {
					result, e = service.Secrets(ctx, user.ID, r.PathValue("id"))
				} else {
					result, e = service.Variables(ctx, user.ID, r.PathValue("id"), r.PathValue("environmentId"))
				}
				return e
			})
			if err != nil {
				return err
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, result)
			return nil
		})
	}
	for _, method := range []string{"POST", "PUT"} {
		path := "/api/projects/{id}/secrets"
		if method == "PUT" {
			path += "/{secretId}"
		}
		h(method+" "+path, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var in projectrelease.SecretInput
			if err = decode(w, r, &in); err != nil {
				return err
			}
			var out projectrelease.ProjectSecret
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				var e error
				out, e = service.SaveSecret(ctx, user.ID, r.PathValue("id"), r.PathValue("secretId"), in, a.config.VaultKey)
				if e != nil {
					return e
				}
				action := "created"
				if r.Method == "PUT" {
					action = "rotated"
				}
				return a.audit.Detail(ctx, user.ID, "project.secrets."+action, requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "id": out.ID, "version": strconv.FormatInt(out.Version, 10)})
			})
			if err != nil {
				return err
			}
			writeJSON(w, 200, out)
			return nil
		})
	}
	h("DELETE /api/projects/{id}/secrets/{secretId}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		if err != nil {
			return fault.Invalid
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			if e := service.DeleteSecret(ctx, user.ID, r.PathValue("id"), r.PathValue("secretId"), version); e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.secrets.deleted", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "id": r.PathValue("secretId")})
		})
		if err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	})
	h("PUT /api/projects/{id}/environments/{environmentId}/variables", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.VariablesInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			if e := service.SaveVariables(ctx, user.ID, r.PathValue("id"), r.PathValue("environmentId"), in); e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.variables.updated", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "environmentId": r.PathValue("environmentId"), "version": strconv.FormatInt(in.Version+1, 10)})
		})
		if err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	})
}
