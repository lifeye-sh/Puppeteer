package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectservicejob"
)

func (a *App) preflightProjectServices(ctx context.Context, actor, projectID, id, ip, request string, target connectivity.AgentServiceTarget) (projectservicejob.PreflightReceipt, error) {
	var out projectservicejob.PreflightReceipt
	store := a.projectServiceStore(request, ip)
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(ip))
	preview, e := store.PreviewDispatch(ctx, actor, projectID, id, serviceTarget(target), auth, a.config.VaultKey)
	if e != nil {
		return out, e
	}
	defer clear(preview.Artifact)
	guard := func(c context.Context) error {
		return store.CheckPreflight(c, actor, projectID, id, serviceTarget(target), preview.Request, auth, false)
	}
	out, e = a.connectivity.PreflightAgentService(ctx, target, preview.Request, preview.Artifact, guard)
	if e != nil {
		return projectservicejob.PreflightReceipt{}, e
	}
	if e = store.CheckPreflight(ctx, actor, projectID, id, serviceTarget(target), preview.Request, auth, true); e != nil {
		return projectservicejob.PreflightReceipt{}, e
	}
	return out, nil
}
func (a *App) routesProjectServicePreflight(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	h("POST /api/projects/{id}/service-runs/{runId}/preflight", func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var empty struct{}
		if e = decode(w, r, &empty); e != nil {
			return e
		}
		select {
		case a.projectFileSlots <- struct{}{}:
			defer func() { <-a.projectFileSlots }()
		default:
			return fault.Conflict
		}
		projectID, id := r.PathValue("id"), r.PathValue("runId")
		run, e := a.projectServiceStore(requestID(r), sourceIP(r)).Get(r.Context(), u.ID, projectID, id, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
		if e != nil {
			return e
		}
		target, e := a.connectivity.ResolveAgentService(r.Context(), run.AssetID, projectID, run.UnitID)
		if e != nil {
			return e
		}
		result, e := a.preflightProjectServices(r.Context(), u.ID, projectID, id, sourceIP(r), requestID(r), target)
		if e != nil {
			return e
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"ready": result.Ready, "checks": result.Checks, "checkedAt": result.ObservedAt, "scope": "systemd-target-prerequisites-v1"})
		return nil
	})
}
