package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

type planTargetView struct {
	BindingID string              `json:"bindingId"`
	Asset     *projectTargetAsset `json:"asset,omitempty"`
}
type projectPlanView struct {
	projectrelease.ReleasePlanDetail
	Targets          []planTargetView `json:"targets"`
	SnapshotRedacted bool             `json:"snapshotRedacted"`
}

func (a *App) projectPlanView(ctx context.Context, user *identity.User, ip string, detail projectrelease.ReleasePlanDetail) (projectPlanView, error) {
	out := projectPlanView{ReleasePlanDetail: detail, Targets: []planTargetView{}}
	for i, t := range out.Snapshot.Targets {
		asset, err := a.projectTargetAsset(ctx, user, t.AssetID, ip)
		if err != nil && !errors.Is(err, fault.Denied) {
			return out, err
		}
		view := planTargetView{BindingID: t.BindingID}
		if err == nil {
			v := targetAsset(asset)
			view.Asset = &v
		} else {
			out.Snapshot.Targets[i].AssetID = ""
			out.SnapshotRedacted = true
		}
		out.Targets = append(out.Targets, view)
	}
	return out, nil
}
func (a *App) routesProjectPlans(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	h("GET /api/projects/{id}/release-overview", a.projectReleaseOverview)
	h("GET /api/projects/{id}/release-history", a.projectReleaseHistory)
	h("GET /api/projects/{id}/plans/{planId}/local-task-definition", a.exportLocalTaskDefinition)
	h("GET /api/projects/{id}/plans/{planId}/windows-installer-definition", a.exportWindowsInstallerDefinition)
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/plans"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.ReleasePlans
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.ReleasePlans(ctx, user.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("GET "+path+"/{planId}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectPlanView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			detail, e := service.ReleasePlan(ctx, user.ID, r.PathValue("id"), r.PathValue("planId"))
			if e != nil {
				return e
			}
			out, e = a.projectPlanView(ctx, user, sourceIP(r), detail)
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
		var in projectrelease.ReleasePlanInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
		}
		defer release()
		var out projectPlanView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			detail, e := service.CreateReleasePlan(ctx, user.ID, r.PathValue("id"), in, func(ctx context.Context, id string) error {
				_, e := a.projectTargetAsset(ctx, user, id, sourceIP(r))
				return e
			})
			if errors.Is(e, projectrelease.ErrPromotionUnverified) {
				return problem(409, "promotion_unverified", "请核对源计划的制品、配置及全部目标当前修订的成功回执。")
			}
			if e != nil {
				return artifactPlatformProblem(e)
			}
			action := "project.plans.created"
			fields := map[string]string{"projectId": r.PathValue("id"), "planId": detail.ID, "snapshotSha256": detail.SnapshotSHA256}
			if detail.PromotionSourcePlanID != "" {
				action = "project.plans.promoted"
				fields["sourcePlanId"] = detail.PromotionSourcePlanID
			}
			if e = a.audit.Detail(ctx, user.ID, action, requestID(r), sourceIP(r), fields); e != nil {
				return e
			}
			out, e = a.projectPlanView(ctx, user, sourceIP(r), detail)
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("DELETE "+path+"/{planId}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			if e := service.DeleteReleasePlan(ctx, user.ID, r.PathValue("id"), r.PathValue("planId")); e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.plans.deleted", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "planId": r.PathValue("planId")})
		})
		if err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	})
}
