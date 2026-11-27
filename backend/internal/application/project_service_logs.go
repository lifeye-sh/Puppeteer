package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
)

func (a *App) routesProjectServiceLogs(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	h("GET /api/projects/{id}/service-runs/{runId}/logs", func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		projectID, id := r.PathValue("id"), r.PathValue("runId")
		store := a.projectServiceStore(requestID(r), sourceIP(r))
		authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
		run, e := store.LogsRequest(r.Context(), u.ID, projectID, id, authorize)
		if e != nil {
			return e
		}
		target, e := a.connectivity.ResolveAgentService(r.Context(), run.AssetID, projectID, run.UnitID)
		if e != nil {
			return e
		}
		guard := func(c context.Context) error {
			return store.CheckLogsTarget(c, u.ID, projectID, id, serviceTarget(target), authorize)
		}
		result, e := a.connectivity.ReadAgentServiceLogs(r.Context(), target, *run.Request, guard)
		if e != nil {
			return e
		}
		if e = store.AuthorizeLogsResult(r.Context(), u.ID, projectID, id, result.Receipt, authorize); e != nil {
			return e
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"text": result.Text, "truncated": result.Truncated, "observedAt": result.ObservedAt, "activeState": result.ActiveState, "scope": "current-service-invocation"})
		return nil
	})
}
