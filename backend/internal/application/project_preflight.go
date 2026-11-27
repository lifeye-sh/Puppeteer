package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

type projectPreflightView struct {
	projectrelease.PreflightReport
	CurrentTargets []planTargetView `json:"currentTargets"`
	Redacted       bool             `json:"redacted"`
}

// Current assets are resolved once per response, not once per history entry.
// Neither historical access checks nor the creator's grants authorize a reader.
func (a *App) preflightViews(ctx context.Context, user *identity.User, ip string, reports []projectrelease.PreflightReport) ([]projectPreflightView, error) {
	out := []projectPreflightView{}
	cache := map[string]*projectTargetAsset{}
	for _, report := range reports {
		v := projectPreflightView{PreflightReport: report, CurrentTargets: []planTargetView{}}
		for i, t := range v.Evidence.Targets {
			asset, seen := cache[t.AssetID]
			if !seen {
				value, err := a.projectTargetAsset(ctx, user, t.AssetID, ip)
				if err != nil && !errors.Is(err, fault.Denied) {
					return nil, err
				}
				if err == nil {
					safe := targetAsset(value)
					asset = &safe
				}
				cache[t.AssetID] = asset
			}
			v.CurrentTargets = append(v.CurrentTargets, planTargetView{BindingID: t.BindingID, Asset: asset})
			if asset == nil {
				v.Redacted = true
				v.Evidence.Targets[i].AssetID = ""
				v.Evidence.Targets[i].Checks = []projectrelease.TargetCheck{{Code: "current-access", Status: "blocked", Message: "当前无权访问此资产，历史目标检查已隐藏；此报告不能作为当前授权依据"}}
			}
		}
		out = append(out, v)
	}
	return out, nil
}
func (a *App) routesProjectPreflight(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/plans/{planId}/preflight"
	h("POST "+path+"/ssh",a.runSSHPreflight)
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var history projectrelease.PreflightReports
		var views []projectPreflightView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			history, e = service.PreflightReports(ctx, user.ID, r.PathValue("id"), r.PathValue("planId"))
			if e != nil {
				return e
			}
			views, e = a.preflightViews(ctx, user, sourceIP(r), history.Items)
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"items": views, "canRun": history.CanRun, "maxCount": history.MaxCount})
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.PreflightInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
		}
		defer release()
		var out projectPreflightView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			report, e := service.RunPreflight(ctx, user.ID, r.PathValue("id"), r.PathValue("planId"), in, a.config.VaultKey, func(ctx context.Context, id string) (string, error) {
				v, e := a.projectTargetAsset(ctx, user, id, sourceIP(r))
				return v.Protocol, e
			})
			if e != nil {
				return e
			}
			if e = a.audit.Detail(ctx, user.ID, "project.plans.preflighted", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "planId": report.PlanID, "reportId": report.ID, "snapshotSha256": report.SnapshotSHA256, "scope": projectrelease.PreflightScope, "ready": "false"}); e != nil {
				return e
			}
			views, e := a.preflightViews(ctx, user, sourceIP(r), []projectrelease.PreflightReport{report})
			if e != nil {
				return e
			}
			out = views[0]
			return nil
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
}
