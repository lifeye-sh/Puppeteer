package application

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	job "puppeteer/backend/internal/platform/projectwindowsjob"
)

func (a *App) routesWindowsOperations(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const path = "/api/projects/{id}/windows-runs/{runId}/operations"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var ops []projectrelease.WindowsOperation
		e = a.db.Within(r.Context(), func(c context.Context) error {
			var err error
			ops, err = a.windowsRunStore(r).WindowsOperations(c, u.ID, r.PathValue("id"), r.PathValue("runId"), projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
			return err
		})
		if e != nil {
			return e
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"items": ops})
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
		auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
		svc := a.windowsRunStore(r)
		project := r.PathValue("id")
		op, created, e := svc.BeginWindowsOperation(r.Context(), u.ID, project, r.PathValue("runId"), in, auth, func(c context.Context, run projectrelease.WindowsRun) error {
			target, e := a.connectivity.ResolveAgentWindowsExecution(c, run.AssetID, project, run.UnitID)
			if e != nil {
				return windowsTargetError(e)
			}
			if target.Scope != run.Scope || !target.OperationsSupported {
				return fault.Conflict
			}
			return nil
		})
		if e != nil {
			return e
		}
		if created {
			if e = a.applyWindowsOperation(r.Context(), u.ID, project, op.ID, false, svc, auth); e != nil {
				clean, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := svc.WindowsOperationLost(clean, project, op.ID); err != nil {
					return err
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]string{"id": op.ID})
		return nil
	})
	h("POST /api/projects/{id}/windows-operations/{operationId}/reconcile", func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var empty struct{}
		if e = decode(w, r, &empty); e != nil {
			return e
		}
		if e = a.applyWindowsOperation(r.Context(), u.ID, r.PathValue("id"), r.PathValue("operationId"), true, a.windowsRunStore(r), projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))); e != nil {
			return e
		}
		w.WriteHeader(204)
		return nil
	})
}
func (a *App) applyWindowsOperation(ctx context.Context, actor, project, id string, resolve bool, svc *projectrelease.ServiceRunStore, auth projectrelease.ReviewAuthorize) error {
	var t connectivity.AgentWindowsExecutionTarget
	var m job.ExecutionMessage
	e := svc.WithWindowsOperation(ctx, actor, project, id, resolve, auth, func(c context.Context, run projectrelease.WindowsRun, o projectrelease.WindowsOperation) error {
		var e error
		t, e = a.connectivity.ResolveAgentWindowsExecution(c, run.AssetID, project, run.UnitID)
		if e != nil {
			return windowsTargetError(e)
		}
		if t.Scope != run.Scope || !t.OperationsSupported {
			return fault.Conflict
		}
		sha, _ := run.Scope.Digest()
		m = job.ExecutionMessage{Type: job.OperationStream, QueryID: uuid.NewString(), ScopeSHA256: sha, ConnectionEpoch: t.ConnectionEpoch, Request: *run.Prepared, IssuedAt: o.IssuedAt, Deadline: o.Deadline, Operation: &o.Operation}
		if resolve {
			m.Type = job.OperationResolveStream
			m.IssuedAt = time.Now().UTC()
			m.Deadline = m.IssuedAt.Add(15 * time.Second)
		}
		return m.Validate()
	})
	if e != nil {
		return e
	}
	guard := func(c context.Context) error {
		return svc.WithWindowsOperation(c, actor, project, id, resolve, auth, func(_ context.Context, r projectrelease.WindowsRun, o projectrelease.WindowsOperation) error {
			if r.Scope != t.Scope || *r.Prepared != m.Request || o.Operation != *m.Operation {
				return fault.Conflict
			}
			return nil
		})
	}
	raw, e := a.connectivity.DispatchAgentWindowsExecution(ctx, t, m, guard)
	if e != nil {
		return windowsTargetError(e)
	}
	return svc.WithWindowsOperation(ctx, actor, project, id, resolve, auth, func(c context.Context, r projectrelease.WindowsRun, o projectrelease.WindowsOperation) error {
		return svc.FinishWindowsOperation(c, actor, r, o, m, raw)
	})
}
