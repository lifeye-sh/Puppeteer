package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
)

func (a *App) routesProjectReviews(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/plans/{planId}/reviews"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.PlanReviews
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.PlanReviews(ctx, u.ID, r.PathValue("id"), r.PathValue("planId"))
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	for _, method := range []string{"POST", "PUT"} {
		route := path
		if method == "PUT" {
			route += "/{reviewId}"
		}
		h(method+" "+route, func(w http.ResponseWriter, r *http.Request) error {
			u, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var create projectrelease.ReviewInput
			var decision projectrelease.ReviewDecision
			if r.Method == "POST" {
				err = decode(w, r, &create)
			} else {
				err = decode(w, r, &decision)
			}
			if err != nil {
				return err
			}
			var out projectrelease.PlanReview
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				var e error
				action := "project.review.requested"
				authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
				if r.Method == "POST" {
					out, e = service.RequestPlanReview(ctx, u.ID, r.PathValue("id"), r.PathValue("planId"), create, authorize)
				} else {
					out, e = service.DecidePlanReview(ctx, u.ID, r.PathValue("id"), r.PathValue("planId"), r.PathValue("reviewId"), decision, authorize)
					action = "project.review." + decision.Decision
				}
				if e != nil {
					return e
				}
				return a.audit.Detail(ctx, u.ID, action, requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "planId": r.PathValue("planId"), "reviewId": out.ID, "snapshotSha256": out.SnapshotSHA256})
			})
			if err != nil {
				return err
			}
			writeJSON(w, 200, out)
			return nil
		})
	}
}
