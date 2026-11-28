package application

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

func (a *App) routesFileOperations(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const path = "/api/projects/{id}/file-runs/{runId}/operations"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var ops []projectrelease.FileOperation
		canOperate := false
		e = a.db.Within(r.Context(), func(c context.Context) error {
			var err error
			svc := a.projectFileStore(requestID(r), sourceIP(r))
			auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
			project, source := r.PathValue("id"), r.PathValue("runId")
			ops, err = svc.FileOperations(c, u.ID, project, source, auth)
			if err != nil {
				return err
			}
			canOperate = svc.CanOperateFile(c, u.ID, project, source, auth, func(run projectrelease.FileRun) bool {
				target, e := a.connectivity.ResolveAgentFiles(c, run.AssetID, project, run.UnitID)
				return e == nil && target.Operations && svc.CheckFileOperationTarget(c, u.ID, run, fileTarget(target)) == nil
			})
			return nil
		})
		if e != nil {
			return e
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"items": ops, "canOperate": canOperate})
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
		svc := a.projectFileStore(requestID(r), sourceIP(r))
		project := r.PathValue("id")
		op, created, e := svc.BeginFileOperation(r.Context(), u.ID, project, r.PathValue("runId"), in, auth, func(c context.Context, run projectrelease.FileRun) error {
			target, e := a.connectivity.ResolveAgentFiles(c, run.AssetID, project, run.UnitID)
			if e != nil {
				return e
			}
			if !target.Operations {
				return fault.Conflict
			}
			return svc.CheckFileOperationTarget(c, u.ID, run, fileTarget(target))
		})
		if e != nil {
			return e
		}
		if created {
			if e = a.applyFileOperation(r.Context(), u.ID, project, op.ID, false, svc, auth); e != nil {
				slog.Debug("release file operation could not be confirmed", "operation", op.ID, "action", op.Action, "error", e)
				clean, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := svc.FileOperationLost(clean, project, op.ID); err != nil {
					return err
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]string{"id": op.ID})
		return nil
	})
	h("POST /api/projects/{id}/file-operations/{operationId}/reconcile", func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var empty struct{}
		if e = decode(w, r, &empty); e != nil {
			return e
		}
		if e = a.applyFileOperation(r.Context(), u.ID, r.PathValue("id"), r.PathValue("operationId"), true, a.projectFileStore(requestID(r), sourceIP(r)), projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))); e != nil {
			return e
		}
		w.WriteHeader(204)
		return nil
	})
}
func (a *App) applyFileOperation(ctx context.Context, actor, project, id string, resolve bool, svc *projectrelease.FileStore, auth projectrelease.ReviewAuthorize) error {
	var t connectivity.AgentFileTarget
	var m projectrunner.FileOperationMessage
	e := svc.WithFileOperation(ctx, actor, project, id, resolve, auth, func(c context.Context, run projectrelease.FileRun, o projectrelease.FileOperation) error {
		var e error
		t, e = a.connectivity.ResolveAgentFiles(c, run.AssetID, project, run.UnitID)
		if e != nil {
			return e
		}
		if !t.Operations {
			return fault.Conflict
		}
		if e = svc.CheckFileOperationTarget(c, actor, run, fileTarget(t)); e != nil {
			return e
		}
		m = projectrunner.FileOperationMessage{Type: projectrunner.FileOperationStream, QueryID: uuid.NewString(), ConnectionEpoch: t.ConnectionEpoch, Source: *run.Request, IssuedAt: o.IssuedAt, Deadline: o.Deadline, Operation: o.FileOperation}
		if resolve {
			m.Type = projectrunner.FileOperationResolveStream
			m.IssuedAt = time.Now().UTC()
			m.Deadline = m.IssuedAt.Add(15 * time.Second)
		}
		return m.Fresh(time.Now().UTC())
	})
	if e != nil {
		return fmt.Errorf("authorize file operation: %w", e)
	}
	guard := func(c context.Context) error {
		return svc.WithFileOperation(c, actor, project, id, resolve, auth, func(tx context.Context, r projectrelease.FileRun, o projectrelease.FileOperation) error {
			current, e := r.Request.Digest()
			pinned, err := m.Source.Digest()
			if e != nil || err != nil || current != pinned || o.FileOperation != m.Operation {
				return fault.Conflict
			}
			return svc.CheckFileOperationTarget(tx, actor, r, fileTarget(t))
		})
	}
	raw, e := a.connectivity.DispatchAgentFileOperation(ctx, t, m, guard)
	if e != nil {
		return fmt.Errorf("receive agent operation evidence: %w", e)
	}
	e = svc.WithFileOperation(ctx, actor, project, id, resolve, auth, func(c context.Context, r projectrelease.FileRun, o projectrelease.FileOperation) error {
		return svc.FinishFileOperation(c, actor, r, o, m, raw)
	})
	if e != nil {
		return fmt.Errorf("commit file operation evidence: %w", e)
	}
	return nil
}
