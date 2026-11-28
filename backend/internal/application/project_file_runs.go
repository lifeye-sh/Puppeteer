package application

import (
	"context"
	"errors"
	"net/http"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"strconv"
	"time"
)

func (a *App) projectFileStore(request, ip string) *projectrelease.FileStore {
	return projectrelease.NewFileStore(a.db, func(ctx context.Context, e projectrelease.FileAudit) error {
		details := map[string]string{"projectId": e.ProjectID, "runId": e.RunID, "fromState": e.FromState, "toState": e.ToState}
		if e.OperationID != "" {
			details["operationId"] = e.OperationID
			return a.audit.Detail(ctx, e.ActorID, e.Action, request, ip, details)
		}
		if err := a.audit.Detail(ctx, e.ActorID, e.Action, request, ip, details); err != nil {
			return err
		}
		return a.enqueueProjectRelease(ctx, "files", e.ProjectID, e.RunID, e.FromState, e.ToState)
	})
}
func fileTarget(t connectivity.AgentFileTarget) projectrelease.FileTarget {
	return projectrelease.FileTarget{IISScopeSHA256: t.IISScopeSHA256, Retention: t.Retention, Compose: t.Compose, RunnerID: t.AgentID, DirectorySHA256: t.DirectorySHA256, Platform: t.Capability.Platform}
}
func (a *App) reconcileProjectFiles(ctx context.Context, actor, projectID, id, ip, request string) error {
	return a.confirmProjectFiles(ctx, actor, projectID, id, ip, request, false)
}
func (a *App) confirmProjectFiles(ctx context.Context, actor, projectID, id, ip, request string, completeRecord bool) error {
	return a.confirmAuthorizedProjectFiles(ctx, actor, projectID, id, ip, request, completeRecord, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(ip)))
}

func (a *App) confirmAuthorizedProjectFiles(ctx context.Context, actor, projectID, id, ip, request string, completeRecord bool, authorize projectrelease.ReviewAuthorize) error {
	store := a.projectFileStore(request, ip)
	run, err := store.ReconciliationRequest(ctx, actor, projectID, id, authorize)
	if err != nil {
		return err
	}
	if run.State == projectrunner.Succeeded || run.State == projectrunner.Failed {
		return nil
	}
	target, err := a.connectivity.ResolveAgentFiles(ctx, run.AssetID, projectID, run.UnitID)
	if err != nil {
		return err
	}
	guard := func(c context.Context) error {
		return store.CheckReconciliationTarget(c, actor, projectID, id, fileTarget(target), authorize)
	}
	var raw []byte
	if completeRecord {
		raw, err = a.connectivity.ReconcileAgentFiles(ctx, target, *run.Request, guard)
	} else {
		raw, err = a.connectivity.ConfirmAgentFiles(ctx, target, *run.Request, guard)
	}
	if err != nil {
		return err
	}
	return store.ConfirmResult(ctx, actor, projectID, id, raw, authorize)
}
func (a *App) runProjectFiles(ctx context.Context, actor, projectID, id, ip, requestID string) error {
	select {
	case a.projectFileSlots <- struct{}{}:
		defer func() { <-a.projectFileSlots }()
	default:
		return fault.Conflict
	}
	store := a.projectFileStore(requestID, ip)
	authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(ip))
	r, err := store.Get(ctx, actor, projectID, id, authorize)
	if err != nil {
		return err
	}
	if r.ActorID != actor {
		return fault.Denied
	}
	target, err := a.connectivity.ResolveAgentFiles(ctx, r.AssetID, projectID, r.UnitID)
	if err != nil {
		return err
	}
	dispatch, err := store.Begin(ctx, actor, projectID, id, fileTarget(target), authorize)
	if err != nil {
		return err
	}
	defer clear(dispatch.Artifact)
	guard := func(c context.Context) error {
		return store.Guard(c, actor, projectID, id, dispatch.ClaimToken, authorize)
	}
	raw, err := a.connectivity.ApplyAgentFiles(ctx, target, dispatch.Request, dispatch.Artifact, guard)
	if err == nil {
		err = store.Complete(ctx, actor, projectID, id, dispatch.ClaimToken, raw, authorize)
	}
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return errors.Join(err, store.Lost(cleanup, projectID, id, dispatch.ClaimToken))
	}
	return nil
}

type projectFileView struct {
	CanInspectIIS         bool                `json:"canInspectIis,omitempty"`
	CanInspectCompose     bool                `json:"canInspectCompose,omitempty"`
	CurrentArtifactSHA256 string              `json:"currentArtifactSha256,omitempty"`
	Retention             string              `json:"retention,omitempty"`
	ID                    string              `json:"id"`
	PlanID                string              `json:"planId"`
	ReviewID              string              `json:"reviewId"`
	SnapshotSHA256        string              `json:"snapshotSha256"`
	State                 projectrunner.State `json:"state"`
	Reason                string              `json:"reason"`
	CreatedAt             time.Time           `json:"createdAt"`
	QueueUntil            time.Time           `json:"queueUntil"`
	StartedAt             *time.Time          `json:"startedAt"`
	Deadline              *time.Time          `json:"deadline"`
	EndedAt               *time.Time          `json:"endedAt"`
	Asset                 *projectTargetAsset `json:"asset"`
	Redacted              bool                `json:"redacted"`
	CanStart              bool                `json:"canStart"`
	CanCancel             bool                `json:"canCancel"`
	CanReconcile          bool                `json:"canReconcile"`
	CanPrepareRollback    bool                `json:"canPrepareRollback"`
	Revision              *int64              `json:"revision"`
	ManifestSHA256        string              `json:"manifestSha256,omitempty"`
	ConfirmedAt           *time.Time          `json:"confirmedAt,omitempty"`
}

func (a *App) projectFileViews(ctx context.Context, u *identity.User, ip string, h projectrelease.FileHistory) ([]projectFileView, error) {
	out := []projectFileView{}
	for _, r := range h.Items {
		var asset *projectTargetAsset
		value, err := a.projectTargetAsset(ctx, u, r.AssetID, ip)
		if err != nil && !errors.Is(err, fault.Denied) {
			return nil, err
		}
		if err == nil {
			safe := targetAsset(value)
			asset = &safe
		}
		v := projectFileView{ID: r.ID, PlanID: r.PlanID, ReviewID: r.ReviewID, SnapshotSHA256: r.SnapshotSHA256, State: r.State, Reason: r.Reason, CreatedAt: r.CreatedAt, QueueUntil: r.QueueUntil, StartedAt: r.StartedAt, Deadline: r.Deadline, EndedAt: r.EndedAt, Asset: asset, Redacted: asset == nil}
		v.CanStart = asset != nil && h.CanCreate && r.ActorID == u.ID && r.State == projectrunner.Queued && h.Now.Before(r.QueueUntil)
		v.CanCancel = asset != nil && (r.ActorID == u.ID || h.Owner) && (r.State == projectrunner.Queued || r.State == projectrunner.Running)
		v.CanInspectIIS = asset != nil && h.CanOperate && r.Request != nil && r.Request.IIS != nil && r.Receipt != nil
		v.CanInspectCompose = asset != nil && h.CanOperate && r.Request != nil && r.Request.Compose != nil && r.Receipt != nil
		v.CanReconcile = asset != nil && h.CanOperate && r.State == projectrunner.Unknown
		v.CanPrepareRollback = r.Request != nil && asset != nil && h.CanRollback && r.State == projectrunner.Succeeded
		if asset != nil && r.Receipt != nil {
			revision := r.Receipt.Revision
			v.Revision = &revision
			v.ManifestSHA256 = r.Receipt.ManifestSHA256
			v.Retention = r.Receipt.Retention
			v.CurrentArtifactSHA256 = r.Receipt.CurrentArtifactSHA256
			if !r.Receipt.ConfirmedAt.IsZero() {
				v.ConfirmedAt = &r.Receipt.ConfirmedAt
			}
		}
		out = append(out, v)
	}
	return out, nil
}
func (a *App) routesProjectFileRuns(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	a.routesComposeRuntime(h)
	a.routesFileOperations(h)
	a.routesProjectFileRollback(h)
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/plans/{planId}/file-runs"
	h("GET "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		page := 1
		if raw := r.URL.Query().Get("page"); raw != "" {
			page, err = strconv.Atoi(raw)
			if err != nil {
				return fault.Invalid
			}
		}
		var history projectrelease.FileHistory
		var views []projectFileView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			history, e = a.projectFileStore("", "").History(ctx, u.ID, r.PathValue("id"), r.PathValue("planId"), page)
			if e != nil {
				return e
			}
			views, e = a.projectFileViews(ctx, u, sourceIP(r), history)
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"items": views, "total": history.Total, "pageSize": 25, "canCreate": history.CanCreate, "maxCount": projectrelease.MaxFileRuns})
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.FileRunInput
		if err = decode(w, r, &in); err != nil {
			return err
		}
		var unit string
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			plan, e := service.ReleasePlan(ctx, u.ID, r.PathValue("id"), r.PathValue("planId"))
			if e != nil {
				return e
			}
			if _, e = a.projectTargetAsset(ctx, u, in.AssetID, sourceIP(r)); e != nil {
				return e
			}
			unit = plan.UnitID
			return nil
		})
		if err != nil {
			return err
		}
		target, err := a.connectivity.ResolveAgentFiles(r.Context(), in.AssetID, r.PathValue("id"), unit)
		if err != nil {
			return err
		}
		out, err := a.projectFileStore(requestID(r), sourceIP(r)).Create(r.Context(), u.ID, r.PathValue("id"), r.PathValue("planId"), in, fileTarget(target), projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]string{"id": out.ID})
		return nil
	})
	h("GET /api/projects/{id}/file-runs/{runId}", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var history projectrelease.FileHistory
		var views []projectFileView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			history, e = a.projectFileStore("", "").Detail(ctx, u.ID, r.PathValue("id"), r.PathValue("runId"))
			if e != nil {
				return e
			}
			views, e = a.projectFileViews(ctx, u, sourceIP(r), history)
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, struct {
			projectFileView
			Events []projectrelease.FileEvent `json:"events"`
		}{views[0], history.Events})
		return nil
	})
	for _, action := range []string{"start", "cancel", "reconcile", "confirm-applied"} {
		h("POST /api/projects/{id}/file-runs/{runId}/"+action, func(w http.ResponseWriter, r *http.Request) error {
			u, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var empty struct{}
			if err = decode(w, r, &empty); err != nil {
				return err
			}
			if action == "start" {
				err = a.runProjectFiles(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), sourceIP(r), requestID(r))
			} else if action == "reconcile" {
				err = a.reconcileProjectFiles(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), sourceIP(r), requestID(r))
			} else if action == "confirm-applied" {
				err = a.confirmProjectFiles(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), sourceIP(r), requestID(r), true)
			} else {
				err = a.projectFileStore(requestID(r), sourceIP(r)).Cancel(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
			}
			if err != nil {
				return err
			}
			w.WriteHeader(204)
			return nil
		})
	}
}
