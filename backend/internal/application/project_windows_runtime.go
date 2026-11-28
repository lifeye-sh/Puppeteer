package application

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	job "puppeteer/backend/internal/platform/projectwindowsjob"
)

func (a *App) readWindowsRuntime(w http.ResponseWriter, r *http.Request) error {
	return a.readWindowsObservation(w, r, job.ExecutionRuntimeStream)
}
func (a *App) readWindowsLogs(w http.ResponseWriter, r *http.Request) error {
	return a.readWindowsObservation(w, r, job.OutputStream)
}
func (a *App) readWindowsObservation(w http.ResponseWriter, r *http.Request, kind string) error {
	u, e := a.require(r, "project.manage")
	if e != nil {
		return e
	}
	ctx := r.Context()
	projectID, id := r.PathValue("id"), r.PathValue("runId")
	svc := a.windowsRunStore(r)
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
	var run projectrelease.WindowsRun
	load := func(c context.Context) error {
		var err error
		run, err = svc.WindowsRuntimeRun(c, u.ID, projectID, id, auth)
		return err
	}
	if e = a.db.Within(ctx, load); e != nil {
		return e
	}
	t, e := a.connectivity.ResolveAgentWindowsExecution(ctx, run.AssetID, projectID, run.UnitID)
	if e != nil {
		return windowsTargetError(e)
	}
	if t.Scope != run.Scope {
		return fault.Conflict
	}
	scopeSHA, _ := run.Scope.Digest()
	now := time.Now().UTC()
	m := job.ExecutionMessage{Type: kind, QueryID: uuid.NewString(), ScopeSHA256: scopeSHA, ConnectionEpoch: t.ConnectionEpoch, Request: *run.Prepared, IssuedAt: now, Deadline: now.Add(15 * time.Second)}
	guard := func(c context.Context) error {
		return a.db.Within(c, func(tx context.Context) error {
			current, err := svc.WindowsRuntimeRun(tx, u.ID, projectID, id, auth)
			if err != nil {
				return err
			}
			if current.Scope != run.Scope || *current.Prepared != m.Request {
				return fault.Conflict
			}
			return nil
		})
	}
	raw, e := a.connectivity.DispatchAgentWindowsExecution(ctx, t, m, guard)
	if e != nil {
		return windowsTargetError(e)
	}
	proof, e := job.DecodeExecutionReceipt(raw, run.Scope, m)
	if e != nil {
		return e
	}
	if e = a.db.Within(ctx, func(c context.Context) error {
		if e := load(c); e != nil {
			return e
		}
		if kind == job.OutputStream {
			return a.audit.Detail(c, u.ID, "project.windows.logs_viewed", requestID(r), sourceIP(r), map[string]string{"projectId": projectID, "runId": id})
		}
		return a.audit.Detail(c, u.ID, "project.windows.runtime_checked", requestID(r), sourceIP(r), map[string]string{"projectId": projectID, "runId": id, "state": proof.Runtime.State})
	}); e != nil {
		return e
	}
	w.Header().Set("Cache-Control", "no-store")
	if kind == job.OutputStream {
		writeJSON(w, 200, map[string]any{"text": string(proof.Output.Body), "truncated": proof.Output.Truncated, "processId": proof.Output.ProcessID, "observedAt": proof.ObservedAt})
		return nil
	}
	writeJSON(w, 200, proof.Runtime)
	return nil
}
