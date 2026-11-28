package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"strconv"
	"time"
)

type projectServiceOperationView struct {
	ID           string              `json:"id"`
	SourceRunID  string              `json:"sourceRunId"`
	Action       string              `json:"action"`
	State        projectrunner.State `json:"state"`
	Reason       string              `json:"reason"`
	CreatedAt    time.Time           `json:"createdAt"`
	EndedAt      *time.Time          `json:"endedAt"`
	CanStart     bool                `json:"canStart"`
	CanCancel    bool                `json:"canCancel"`
	CanResolve   bool                `json:"canResolve"`
	CanReconcile bool                `json:"canReconcile"`
}

func operationView(r projectrelease.ServiceOperation, actor string) projectServiceOperationView {
	return projectServiceOperationView{ID: r.ID, SourceRunID: r.SourceRunID, Action: r.Action, State: r.State, Reason: r.Reason, CreatedAt: r.CreatedAt, EndedAt: r.EndedAt, CanStart: r.ActorID == actor && r.State == projectrunner.Queued && time.Now().Before(r.QueueUntil), CanCancel: r.ActorID == actor && (r.State == projectrunner.Queued || r.State == projectrunner.Running), CanResolve: r.State == projectrunner.Unknown && r.Deadline != nil && !time.Now().Before(*r.Deadline), CanReconcile: r.State == projectrunner.Unknown}
}
func (a *App) runServiceOperation(ctx context.Context, actor, project, id, ip, request string, recovery bool, resolve ...bool) error {
	return a.runAuthorizedServiceOperation(ctx, actor, project, id, ip, request, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(ip)), recovery, resolve...)
}

func (a *App) runAuthorizedServiceOperation(ctx context.Context, actor, project, id, ip, request string, authorize projectrelease.ReviewAuthorize, recovery bool, resolve ...bool) error {
	select {
	case a.projectFileSlots <- struct{}{}:
		defer func() { <-a.projectFileSlots }()
	default:
		return fault.Conflict
	}
	store := a.projectServiceStore(request, ip)
	op, source, e := store.GetOperation(ctx, actor, project, id, authorize)
	if e != nil {
		return e
	}
	if recovery && (op.State == projectrunner.Succeeded || op.State == projectrunner.Failed) {
		return nil
	}
	target, e := a.connectivity.ResolveAgentService(ctx, op.AssetID, project, op.UnitID)
	if e != nil {
		return e
	}
	if !target.OperationSupported {
		return fault.Conflict
	}
	if recovery {
		if len(resolve) == 1 && resolve[0] && (op.Deadline == nil || time.Now().Before(*op.Deadline)) {
			return fault.Conflict
		}
		if op.Request == nil || source.Request == nil {
			return fault.Conflict
		}
		guard := func(c context.Context) error {
			return store.CheckOperationRecovery(c, actor, project, id, serviceTarget(target), authorize)
		}
		raw, e := a.connectivity.ApplyAgentServiceOperation(ctx, target, *op.Request, *source.Request, true, guard, resolve...)
		if e != nil {
			return e
		}
		return store.ConfirmOperation(ctx, actor, project, id, raw, authorize)
	}
	dispatch, e := store.BeginOperation(ctx, actor, project, id, serviceTarget(target), authorize)
	if e != nil {
		return e
	}
	guard := func(c context.Context) error {
		return store.GuardOperation(c, actor, project, id, dispatch.ClaimToken, serviceTarget(target), authorize)
	}
	raw, e := a.connectivity.ApplyAgentServiceOperation(ctx, target, dispatch.Request, *dispatch.Source.Request, false, guard)
	if e == nil {
		e = store.CompleteOperation(ctx, actor, project, id, dispatch.ClaimToken, raw, authorize)
	}
	if e != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return errors.Join(e, store.LostOperation(cleanup, project, id, dispatch.ClaimToken))
	}
	return nil
}
func (a *App) routesProjectServiceOperations(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	path := "/api/projects/{id}/service-runs/{runId}/operations"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		page := 1
		if raw := r.URL.Query().Get("page"); raw != "" {
			page, e = strconv.Atoi(raw)
			if e != nil {
				return fault.Invalid
			}
		}
		items, total, e := a.projectServiceStore("", sourceIP(r)).OperationHistory(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), page, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
		if e != nil {
			return e
		}
		out := []projectServiceOperationView{}
		for _, v := range items {
			out = append(out, operationView(v, u.ID))
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"items": out, "total": total, "pageSize": 25})
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var in projectrelease.ServiceOperationInput
		if e = decode(w, r, &in); e != nil {
			return e
		}
		op, e := a.projectServiceStore(requestID(r), sourceIP(r)).CreateOperation(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), in, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
		if e != nil {
			return e
		}
		writeJSON(w, 200, map[string]string{"id": op.ID})
		return nil
	})
	for _, action := range []string{"start", "cancel", "reconcile", "resolve-interrupted"} {
		h("POST /api/projects/{id}/service-operations/{operationId}/"+action, func(w http.ResponseWriter, r *http.Request) error {
			u, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			var empty struct{}
			if e = decode(w, r, &empty); e != nil {
				return e
			}
			if action == "cancel" {
				e = a.projectServiceStore(requestID(r), sourceIP(r)).CancelOperation(r.Context(), u.ID, r.PathValue("id"), r.PathValue("operationId"), projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
			} else {
				e = a.runServiceOperation(r.Context(), u.ID, r.PathValue("id"), r.PathValue("operationId"), sourceIP(r), requestID(r), action != "start", action == "resolve-interrupted")
			}
			if e != nil {
				return e
			}
			w.WriteHeader(204)
			return nil
		})
	}
}
