package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"strconv"
)

func (a *App) routesProjectConfiguration(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	h("GET /api/projects/catalog", func(w http.ResponseWriter, r *http.Request) error {
		if _, err := a.require(r, "project.manage"); err != nil {
			return err
		}
		writeJSON(w, 200, projectrelease.ConfigurationCatalog())
		return nil
	})
	h("GET /api/projects/{id}/configuration", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var result projectrelease.Configuration
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			result, e = service.Configuration(ctx, user.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, result)
		return nil
	})
	for _, kind := range []string{"components", "environments", "units"} {
		for _, method := range []string{"POST", "PUT"} {
			path := " /api/projects/{id}/" + kind
			if method == "PUT" {
				path += "/{childId}"
			}
			h(method+path, func(w http.ResponseWriter, r *http.Request) error {
				user, err := a.require(r, "project.manage")
				if err != nil {
					return err
				}
				projectID, id := r.PathValue("id"), r.PathValue("childId")
				var component projectrelease.ComponentInput
				var environment projectrelease.EnvironmentInput
				var unit projectrelease.UnitInput
				switch kind {
				case "components":
					err = decode(w, r, &component)
				case "environments":
					err = decode(w, r, &environment)
				case "units":
					err = decode(w, r, &unit)
				}
				if err != nil {
					return err
				}
				var result any
				var savedID string
				err = a.db.Within(r.Context(), func(ctx context.Context) error {
					var e error
					switch kind {
					case "components":
						var v projectrelease.Component
						v, e = service.SaveComponent(ctx, user.ID, projectID, id, component)
						result = v
						savedID = v.ID
					case "environments":
						var v projectrelease.Environment
						v, e = service.SaveEnvironment(ctx, user.ID, projectID, id, environment)
						result = v
						savedID = v.ID
					case "units":
						var v projectrelease.Unit
						v, e = service.SaveUnit(ctx, user.ID, projectID, id, unit)
						result = v
						savedID = v.ID
					}
					if e != nil {
						return e
					}
					action := "created"
					if r.Method == "PUT" {
						action = "updated"
					}
					return a.audit.Detail(ctx, user.ID, "project."+kind+"."+action, requestID(r), sourceIP(r), map[string]string{"projectId": projectID, "id": savedID})
				})
				if err != nil {
					return err
				}
				writeJSON(w, 200, result)
				return nil
			})
		}
		h("DELETE /api/projects/{id}/"+kind+"/{childId}", func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
			if err != nil || version < 1 {
				return fault.Invalid
			}
			projectID, id := r.PathValue("id"), r.PathValue("childId")
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				if e := service.DeleteConfiguration(ctx, user.ID, projectID, kind, id, version); e != nil {
					return e
				}
				return a.audit.Detail(ctx, user.ID, "project."+kind+".deleted", requestID(r), sourceIP(r), map[string]string{"projectId": projectID, "id": id})
			})
			if err != nil {
				return err
			}
			w.WriteHeader(204)
			return nil
		})
	}
}
