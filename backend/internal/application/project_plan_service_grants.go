package application

import (
	"context"
	"net/http"

	"puppeteer/backend/internal/modules/projectrelease"
)

func (a *App) routesProjectPlanServiceGrants(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/plan-service-grants"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.PlanServiceGrants
		err = a.db.Within(r.Context(), func(c context.Context) error {
			var e error
			out, e = service.PlanServiceGrants(c, user.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.PlanServiceGrantInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		var out projectrelease.PlanServiceGrant
		err = a.db.Within(r.Context(), func(c context.Context) error {
			var e error
			out, e = service.CreatePlanServiceGrant(c, user.ID, r.PathValue("id"), in, a.promotionAssetAccess(user, sourceIP(r)))
			if e != nil {
				return promotionProblem(e)
			}
			return a.audit.Detail(c, user.ID, "project.plan_service_grants.created", requestID(r), sourceIP(r), map[string]string{"projectId": out.ProjectID, "grantId": out.ID, "clientId": out.ClientID, "unitId": out.UnitID, "sourcePlanId": out.SourcePlanID})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	h("POST "+path+"/{grantId}/revoke", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in struct {
			Version int64 `json:"version"`
		}
		if err = decode(w, r, &in); err != nil {
			return err
		}
		var out projectrelease.PlanServiceGrant
		err = a.db.Within(r.Context(), func(c context.Context) error {
			var e error
			out, e = service.RevokePlanServiceGrant(c, user.ID, r.PathValue("id"), r.PathValue("grantId"), in.Version)
			if e != nil {
				return e
			}
			return a.audit.Detail(c, user.ID, "project.plan_service_grants.revoked", requestID(r), sourceIP(r), map[string]string{"projectId": out.ProjectID, "grantId": out.ID, "clientId": out.ClientID})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
}
