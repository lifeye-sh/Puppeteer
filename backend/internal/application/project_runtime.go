package application

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectiis"
)

func (a *App) routesProjectRuntime(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	a.routesProjectTemplates(h)
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/units/{unitId}/runtime"
	loadRuntime := func(r *http.Request) (projectrelease.UnitRuntime, error) {
		var out projectrelease.UnitRuntime
		user, err := a.require(r, "project.manage")
		if err != nil {
			return out, err
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.Runtime(ctx, user.ID, r.PathValue("id"), r.PathValue("unitId"))
			return e
		})
		return out, err
	}
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		out, err := loadRuntime(r)
		if err != nil {
			return err
		}
		if out.Config != nil && out.Config.TaskSchedule != nil {
			out.TaskScheduleNext, err = out.Config.TaskSchedule.Preview(time.Now())
			if err != nil {
				return err
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("GET "+path+"/iis-proxy-package", func(w http.ResponseWriter, r *http.Request) error {
		out, err := loadRuntime(r)
		if err != nil {
			return err
		}
		if out.Unit.Mode != "iis-proxy" || out.Config == nil || out.Config.Deployment == nil || out.Config.Deployment.IIS == nil {
			return fault.Conflict
		}
		data, err := projectiis.ProxyPackage(out.Config.Deployment.IIS.UpstreamPort)
		if err != nil {
			return fault.Invalid
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="iis-proxy.zip"`)
		_, err = w.Write(data)
		return err
	})
	h("POST "+path+"/task-schedule-preview", func(w http.ResponseWriter, r *http.Request) error {
		out, err := loadRuntime(r)
		if err != nil {
			return err
		}
		if !out.CanEdit {
			return fault.Denied
		}
		var schedule projectrelease.TaskScheduleConfig
		if err = decode(w, r, &schedule); err != nil {
			return err
		}
		if out.Unit.Mode != "task" || schedule.Owner != "platform" {
			return fault.Invalid
		}
		next, err := schedule.Preview(time.Now())
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, next)
		return nil
	})
	for _, method := range []string{"PUT", "DELETE"} {
		h(method+" "+path, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var in projectrelease.RuntimeInput
			if r.Method == "DELETE" {
				in.Version, err = strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
				if err != nil {
					return fault.Invalid
				}
			} else if err = decode(w, r, &in); err != nil {
				return err
			}
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				if e := service.SaveRuntime(ctx, user.ID, r.PathValue("id"), r.PathValue("unitId"), in, r.Method == "DELETE"); e != nil {
					return e
				}
				action := "updated"
				if r.Method == "DELETE" {
					action = "cleared"
				}
				return a.audit.Detail(ctx, user.ID, "project.runtime."+action, requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "unitId": r.PathValue("unitId"), "version": strconv.FormatInt(in.Version+1, 10)})
			})
			if err != nil {
				return err
			}
			w.WriteHeader(204)
			return nil
		})
	}
}
