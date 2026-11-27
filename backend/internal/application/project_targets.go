package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/modules/resource"
	"puppeteer/backend/internal/platform/fault"
	"strconv"
	"time"
)

type projectTargetAsset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Protocol string `json:"protocol"`
}

func targetAsset(v resource.Asset) projectTargetAsset {
	return projectTargetAsset{v.ID, v.Name, v.Host, v.Protocol}
}
func (a *App) projectTargetAsset(ctx context.Context, u *identity.User, id, ip string) (resource.Asset, error) {
	v, err := a.sessionAsset(ctx, u, id)
	if err != nil {
		return v, err
	}
	decision, err := a.policyDecision(ctx, u, id, ip, "connect", "")
	if err != nil {
		return resource.Asset{}, err
	}
	if !decision.Allowed {
		return resource.Asset{}, fault.Denied
	}
	return v, nil
}
func (a *App) routesProjectTargets(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	// Candidates share the asset portal's current grant scope and pagination.
	// Selection is rechecked against access policies when an association is saved.
	h("GET /api/projects/{id}/target-assets", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		if _, err = service.Get(r.Context(), u.ID, r.PathValue("id")); err != nil {
			return err
		}
		filter, err := a.resourceFilter(r, true)
		if err != nil {
			return err
		}
		filter.ID = ""
		assets, total, err := a.resources.List(r.Context(), filter)
		if err != nil {
			return err
		}
		items := []projectTargetAsset{}
		for _, v := range assets {
			items = append(items, targetAsset(v))
		}
		writeJSON(w, 200, map[string]any{"items": items, "total": total})
		return nil
	})
	h("GET /api/projects/{id}/units/{unitId}/targets", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		type targetView struct {
			ID     string                       `json:"id"`
			Asset  *projectTargetAsset          `json:"asset,omitempty"`
			Checks []projectrelease.TargetCheck `json:"checks"`
			Ready  bool                         `json:"ready"`
		}
		items := []targetView{}
		var state projectrelease.TargetState
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			state, e = service.TargetState(ctx, u.ID, r.PathValue("id"), r.PathValue("unitId"))
			if e != nil {
				return e
			}
			for _, binding := range state.Targets {
				v, e := a.projectTargetAsset(ctx, u, binding.AssetID, sourceIP(r))
				if e != nil && !errors.Is(e, fault.Denied) {
					return e
				}
				row := targetView{ID: binding.ID, Checks: projectrelease.BasicTargetChecks(state.Unit, v.Protocol, e == nil, state.Archived)}
				if e == nil {
					asset := targetAsset(v)
					row.Asset = &asset
				}
				items = append(items, row)
			}
			return nil
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"items": items, "unitVersion": state.Unit.Version, "archived": state.Archived, "canEdit": state.CanEdit, "checkedAt": time.Now().UTC(), "ready": false, "scope": "inventory-only"})
		return nil
	})
	h("POST /api/projects/{id}/units/{unitId}/targets", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in struct {
			AssetID string `json:"assetId"`
			Version int64  `json:"version"`
		}
		if err = decode(w, r, &in); err != nil {
			return err
		}
		var id string
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			id, e = service.BindTarget(ctx, u.ID, r.PathValue("id"), r.PathValue("unitId"), in.AssetID, in.Version, func(c context.Context, asset string) error {
				_, e := a.projectTargetAsset(c, u, asset, sourceIP(r))
				return e
			})
			if e != nil {
				return e
			}
			return a.audit.Detail(ctx, u.ID, "project.targets.bound", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "unitId": r.PathValue("unitId"), "id": id})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]string{"id": id})
		return nil
	})
	h("DELETE /api/projects/{id}/units/{unitId}/targets/{targetId}", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		if err != nil || version < 1 {
			return fault.Invalid
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			if e := service.UnbindTarget(ctx, u.ID, r.PathValue("id"), r.PathValue("unitId"), r.PathValue("targetId"), version); e != nil {
				return e
			}
			return a.audit.Detail(ctx, u.ID, "project.targets.unbound", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "unitId": r.PathValue("unitId"), "id": r.PathValue("targetId")})
		})
		if err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	})
}
