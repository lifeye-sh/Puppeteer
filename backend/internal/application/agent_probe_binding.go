package application

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/platform/fault"
	"time"
)

type agentProbeAssetView struct {
	projectTargetAsset
	Version int64 `json:"version"`
}
type agentProbeBindingView struct {
	Version   int64                `json:"version"`
	Bound     bool                 `json:"bound"`
	Revoked   bool                 `json:"revoked"`
	Status    string               `json:"status"`
	Asset     *agentProbeAssetView `json:"asset,omitempty"`
	CheckedAt time.Time            `json:"checkedAt"`
}

func (a *App) agentProbeBindingView(ctx context.Context, u *identity.User, id, ip string) (agentProbeBindingView, error) {
	b, err := a.connectivity.AgentProbeBinding(ctx, id)
	if err != nil {
		return agentProbeBindingView{}, err
	}
	out := agentProbeBindingView{Version: b.Version, Bound: b.AssetID != "", Revoked: b.Revoked, Status: "unbound", CheckedAt: time.Now().UTC()}
	if b.AssetID != "" {
		asset, e := a.projectTargetAsset(ctx, u, b.AssetID, ip)
		if e != nil {
			if !errors.Is(e, fault.Denied) {
				return agentProbeBindingView{}, e
			}
			out.Status = "asset_unavailable"
		} else {
			out.Asset = &agentProbeAssetView{projectTargetAsset: targetAsset(asset), Version: asset.Version}
			out.Status = "awaiting_agent"
			if !b.Current {
				out.Status = "stale"
			} else if !b.Platform.Known() {
				out.Status = "unsupported"
			} else {
				target, e := a.connectivity.ResolveAgentProbe(ctx, b.AssetID)
				if e != nil && !errors.Is(e, connectivity.ErrAgentOffline) && !errors.Is(e, fault.Denied) && !errors.Is(e, pgx.ErrNoRows) {
					return agentProbeBindingView{}, e
				}
				if e == nil && target.AgentID == id && target.BindingVersion == b.Version {
					out.Status = "ready"
				}
			}
		}
	}
	if b.Revoked {
		out.Status = "revoked"
	}
	return out, nil
}

func (a *App) routesAgentProbeBinding(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	path := "/api/admin/agent-gateways/{id}/probe-binding"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "identity.manage")
		if err != nil {
			return err
		}
		var out agentProbeBindingView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = a.agentProbeBindingView(ctx, u, r.PathValue("id"), sourceIP(r))
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("GET "+path+"/assets", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "identity.manage")
		if err != nil {
			return err
		}
		if _, err = a.connectivity.AgentProbeBinding(r.Context(), r.PathValue("id")); err != nil {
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
		items := []agentProbeAssetView{}
		for _, asset := range assets {
			current, e := a.projectTargetAsset(r.Context(), u, asset.ID, sourceIP(r))
			if errors.Is(e, fault.Denied) {
				continue
			}
			if e != nil {
				return e
			}
			items = append(items, agentProbeAssetView{projectTargetAsset: targetAsset(current), Version: current.Version})
		}
		// Total is the authorized inventory count before current access-policy
		// filtering; pages can be empty. No excluded identifier is returned.
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"items": items, "total": total})
		return nil
	})
	h("PUT "+path, func(w http.ResponseWriter, r *http.Request) error {
		if _, err := a.require(r, "identity.manage"); err != nil {
			return err
		}
		var in struct {
			backupProof
			AssetID         *string `json:"assetId"`
			Version         int64   `json:"version"`
			AssetVersion    int64   `json:"assetVersion"`
			ConfirmSameHost bool    `json:"confirmSameHost"`
		}
		if err := decode(w, r, &in); err != nil {
			return err
		}
		if in.AssetID == nil {
			return fault.Invalid
		}
		assetID := *in.AssetID
		if in.Version < 1 || (assetID != "" && (!in.ConfirmSameHost || in.AssetVersion < 1)) || (assetID == "" && in.AssetVersion != 0) {
			return fault.Invalid
		}
		err := a.withPasswordProof(r, in.backupProof, "identity.manage", func(ctx context.Context, u *identity.User) error {
			b, e := a.connectivity.AgentProbeBinding(ctx, r.PathValue("id"))
			if e != nil {
				return e
			}
			if assetID != "" && !b.Platform.Known() {
				return fault.Invalid
			}
			return a.bindAgentProbeTx(ctx, u.ID, r.PathValue("id"), assetID, in.Version, in.AssetVersion, sourceIP(r), requestID(r))
		})
		if err != nil {
			return err
		}
		a.connectivity.DisconnectAgent(r.PathValue("id"))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(204)
		return nil
	})
}
