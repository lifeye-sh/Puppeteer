package application

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projecthostprep"
)

func hostTarget(t connectivity.AgentProbeTarget) projectrelease.HostTarget {
	return projectrelease.HostTarget{AgentID: t.AgentID, AssetVersion: t.AssetVersion, BindingVersion: t.BindingVersion, OS: t.Capability.Platform.OS, Arch: t.Capability.Platform.Architecture}
}
func (a *App) hostPreparationAudit(c context.Context, r *http.Request, actor, project, action string, v projectrelease.HostPreparation) error {
	return a.audit.Detail(c, actor, "project.host_preparations."+action, requestID(r), sourceIP(r), map[string]string{"projectId": project, "id": v.ID, "planId": v.PlanID, "digest": v.Digest, "state": v.State})
}
func (a *App) routesHostPreparations(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	path := "/api/projects/{id}/plans/{planId}/targets/{assetId}/host-preparations"
	s := projectrelease.New(a.db)
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Cache-Control", "no-store")
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		project, plan, asset := r.PathValue("id"), r.PathValue("planId"), r.PathValue("assetId")
		auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
		var runs []projectrelease.HostPreparation
		opts := []projecthostprep.Scope{}
		online := false
		e = a.db.Within(r.Context(), func(c context.Context) error {
			var e error
			runs, e = s.HostList(c, u.ID, project, plan, asset, auth)
			if e != nil {
				return e
			}
			d, e := s.ReleasePlan(c, u.ID, project, plan)
			if e != nil {
				return e
			}
			t, e := a.connectivity.ResolveAgentProbe(c, asset)
			if e == nil {
				opts, e = a.connectivity.HostPreparations(c, t, project, d.UnitID)
				online = e == nil
			}
			return nil
		})
		if e != nil {
			return e
		}
		writeJSON(w, 200, map[string]any{"items": runs, "sources": opts, "online": online})
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Cache-Control", "no-store")
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var in struct {
			Scope projecthostprep.Scope `json:"scope"`
			Key   string                `json:"idempotencyKey"`
		}
		if e = decode(w, r, &in); e != nil {
			return e
		}
		project, plan, asset := r.PathValue("id"), r.PathValue("planId"), r.PathValue("assetId")
		auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
		var out projectrelease.HostPreparation
		e = a.db.Within(r.Context(), func(c context.Context) error {
			d, e := s.HostPlan(c, u.ID, project, plan, asset, "prepare", auth)
			if e != nil {
				return e
			}
			t, e := a.connectivity.ResolveAgentProbe(c, asset)
			if e != nil {
				return e
			}
			opts, e := a.connectivity.HostPreparations(c, t, project, d.UnitID)
			if e != nil {
				return e
			}
			if !slices.Contains(opts, in.Scope) {
				return fault.Denied
			}
			out, e = s.CreateHostPreparation(c, u.ID, project, plan, asset, in.Key, in.Scope, hostTarget(t), auth)
			if e != nil {
				return e
			}
			return a.hostPreparationAudit(c, r, u.ID, project, "requested", out)
		})
		if e != nil {
			return e
		}
		writeJSON(w, 200, out)
		return nil
	})
	for _, op := range []string{"approve", "reject", "cancel", "apply", "check"} {
		h("POST /api/projects/{id}/host-preparations/{preparationId}/"+op, func(w http.ResponseWriter, r *http.Request) error {
			w.Header().Set("Cache-Control", "no-store")
			u, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			var in struct {
				Version int64  `json:"version"`
				Digest  string `json:"digest"`
			}
			if e = decode(w, r, &in); e != nil {
				return e
			}
			project, id := r.PathValue("id"), r.PathValue("preparationId")
			auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
			var out projectrelease.HostPreparation
			var target connectivity.AgentProbeTarget
			network := op == "apply" || op == "check"
			if network {
				release, ok := a.tryHeavy()
				if !ok {
					return fault.Conflict
				}
				defer release()
			}
			e = a.db.Within(r.Context(), func(c context.Context) error {
				var e error
				out, e = s.HostAction(c, u.ID, project, id, op, in.Digest, in.Version, auth)
				if e != nil {
					return e
				}
				if network {
					target, e = a.connectivity.ResolveAgentProbe(c, out.AssetID)
					if e != nil {
						return e
					}
					if !out.Matches(hostTarget(target)) {
						return fault.Conflict
					}
					opts, e := a.connectivity.HostPreparations(c, target, project, out.Scope.UnitID)
					if e != nil {
						return e
					}
					if !slices.Contains(opts, out.Scope) {
						return fault.Denied
					}
				}
				if op == "check" {
					return nil
				}
				return a.hostPreparationAudit(c, r, u.ID, project, op, out)
			})
			if e != nil {
				return e
			}
			if network {
				guardOp := "guard"
				limit := *out.Deadline
				if op == "check" {
					guardOp = "check"
					limit = time.Now().UTC().Add(30 * time.Second)
				}
				checkTx := func(tx context.Context) error {
					if _, e := s.HostAction(tx, u.ID, project, id, guardOp, out.Digest, out.Version, auth); e != nil {
						return e
					}
					return a.connectivity.CheckAgentProbe(tx, target)
				}
				guard := func(c context.Context) error { return a.db.Within(c, checkTx) }
				now := time.Now().UTC()
				m := projecthostprep.Message{Type: projecthostprep.Stream, Operation: op, AgentID: target.AgentID, AssetID: out.AssetID, RequestID: id, QueryID: uuid.NewString(), Scope: out.Scope, PlanSHA: out.Digest, Epoch: target.ConnectionEpoch, IssuedAt: now, Deadline: limit}
				life, done := a.guardedNetworkLifeUntil(r.Context(), guard, limit)
				result, e := a.connectivity.RunHostPreparation(life, target, m, guard)
				done()
				state := result.State
				if e != nil {
					if op == "check" {
						return e
					}
					state = "unknown"
				}
				c, end := context.WithTimeout(context.Background(), 5*time.Second)
				defer end()
				if e = a.db.Within(c, func(tx context.Context) error {
					if state != "unknown" {
						if e := checkTx(tx); e != nil {
							return e
						}
					}
					var e error
					out, e = s.RecordHostResult(tx, out, state)
					if e != nil {
						return e
					}
					return a.hostPreparationAudit(tx, r, u.ID, project, "observed", out)
				}); e != nil {
					return e
				}
			}
			writeJSON(w, 200, out)
			return nil
		})
	}
}
