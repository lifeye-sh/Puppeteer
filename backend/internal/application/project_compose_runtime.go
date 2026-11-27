package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
)

func (a *App) routesComposeRuntime(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	for _, mode := range []string{"compose", "iis"} {
		h("GET /api/projects/{id}/file-runs/{runId}/"+mode+"-runtime", func(w http.ResponseWriter, r *http.Request) error {
			w.Header().Set("Cache-Control", "no-store")
			u, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			project, id := r.PathValue("id"), r.PathValue("runId")
			ctx := r.Context()
			authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
			store := a.projectFileStore(requestID(r), sourceIP(r))
			run, err := store.FileRuntimeRequest(ctx, u.ID, project, id, mode, nil, nil, authorize)
			if err != nil {
				return err
			}
			t, err := a.connectivity.ResolveAgentFiles(ctx, run.AssetID, project, run.UnitID)
			if err != nil {
				return err
			}
			target := fileTarget(t)
			guard := func(c context.Context) error {
				_, err := store.FileRuntimeRequest(c, u.ID, project, id, mode, &target, nil, authorize)
				return err
			}
			observation, err := a.connectivity.ReadAgentFileRuntime(ctx, t, *run.Request, guard)
			if err != nil {
				return err
			}
			if _, err = store.FileRuntimeRequest(ctx, u.ID, project, id, mode, &target, &observation.Receipt, authorize); err != nil {
				return err
			}
			state := "healthy"
			if observation.Receipt.Reason == "health_failed_removed" {
				state = "removed"
			} else if observation.Receipt.Reason == "health_failed_rolled_back" {
				state = "previous_healthy"
			}
			if observation.RuntimeState != "" {
				state = observation.RuntimeState
			}
			writeJSON(w, 200, map[string]any{"observedAt": observation.ObservedAt, "state": state, "revision": observation.Receipt.Revision})
			return nil
		})
	}
}
