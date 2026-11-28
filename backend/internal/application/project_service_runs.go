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
	"puppeteer/backend/internal/platform/projectservicejob"
	"strconv"
	"time"
)

func (a *App) projectServiceStore(request, ip string) *projectrelease.ServiceRunStore {
	return projectrelease.NewServiceRunStore(a.db, func(ctx context.Context, e projectrelease.ServiceAudit) error {
		if err := a.audit.Detail(ctx, e.ActorID, e.Action, request, ip, map[string]string{"projectId": e.ProjectID, "runId": e.RunID, "operationId": e.OperationID, "fromState": e.FromState, "toState": e.ToState}); err != nil {
			return err
		}
		if e.OperationID != "" {
			return nil
		}
		return a.enqueueProjectRelease(ctx, "systemd", e.ProjectID, e.RunID, e.FromState, e.ToState)
	})
}
func serviceTarget(t connectivity.AgentServiceTarget) projectrelease.ServiceTarget {
	return projectrelease.ServiceTarget{RunnerID: t.AgentID, Scope: t.Scope, Platform: t.Capability.Platform, EnvironmentSupported: t.EnvironmentSupported, RetentionSupported: t.RetentionSupported, StateDirectorySupported: t.StateDirectorySupported}
}
func (a *App) reconcileProjectServices(ctx context.Context, actor, projectID, id, ip, request string) error {
	return a.reconcileAuthorizedProjectServices(ctx, actor, projectID, id, ip, request, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(ip)))
}

func (a *App) reconcileAuthorizedProjectServices(ctx context.Context, actor, projectID, id, ip, request string, authorize projectrelease.ReviewAuthorize) error {
	store := a.projectServiceStore(request, ip)
	run, err := store.ReconciliationRequest(ctx, actor, projectID, id, authorize)
	if err != nil {
		return err
	}
	if run.State == projectrunner.Succeeded || run.State == projectrunner.Failed {
		return nil
	}
	target, err := a.connectivity.ResolveAgentService(ctx, run.AssetID, projectID, run.UnitID)
	if err != nil {
		return err
	}
	guard := func(c context.Context) error {
		return store.CheckReconciliationTarget(c, actor, projectID, id, serviceTarget(target), authorize)
	}
	raw, err := a.connectivity.ConfirmAgentService(ctx, target, *run.Request, guard)
	if err != nil {
		return err
	}
	return store.ConfirmResult(ctx, actor, projectID, id, raw, authorize)
}
func (a *App) runProjectServices(ctx context.Context, actor, projectID, id, ip, requestID string) error {
	select {
	case a.projectFileSlots <- struct{}{}:
		defer func() { <-a.projectFileSlots }()
	default:
		return fault.Conflict
	}
	store := a.projectServiceStore(requestID, ip)
	authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(ip))
	r, err := store.Get(ctx, actor, projectID, id, authorize)
	if err != nil {
		return err
	}
	if r.ActorID != actor {
		return fault.Denied
	}
	target, err := a.connectivity.ResolveAgentService(ctx, r.AssetID, projectID, r.UnitID)
	if err != nil {
		return err
	}
	preflight, err := a.preflightProjectServices(ctx, actor, projectID, id, ip, requestID, target)
	if err != nil {
		return err
	}
	if !preflight.Ready {
		return fault.Conflict
	}
	dispatch, err := store.Begin(ctx, actor, projectID, id, serviceTarget(target), authorize, a.config.VaultKey)
	if err != nil {
		return err
	}
	defer clear(dispatch.Artifact)
	defer clear(dispatch.Environment)
	guard := func(c context.Context) error {
		return store.Guard(c, actor, projectID, id, dispatch.ClaimToken, authorize)
	}
	raw, err := a.connectivity.ApplyAgentService(ctx, target, dispatch.Request, dispatch.Artifact, guard, dispatch.Environment)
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

type projectServiceView struct {
	PreparedExecutable string              `json:"preparedExecutable,omitempty"`
	Retention          string              `json:"retention,omitempty"`
	ID                 string              `json:"id"`
	PlanID             string              `json:"planId"`
	ReviewID           string              `json:"reviewId"`
	SnapshotSHA256     string              `json:"snapshotSha256"`
	State              projectrunner.State `json:"state"`
	Reason             string              `json:"reason"`
	CreatedAt          time.Time           `json:"createdAt"`
	QueueUntil         time.Time           `json:"queueUntil"`
	StartedAt          *time.Time          `json:"startedAt"`
	Deadline           *time.Time          `json:"deadline"`
	EndedAt            *time.Time          `json:"endedAt"`
	Asset              *projectTargetAsset `json:"asset"`
	Redacted           bool                `json:"redacted"`
	CanStart           bool                `json:"canStart"`
	CanCancel          bool                `json:"canCancel"`
	CanReconcile       bool                `json:"canReconcile"`
	CanPrepareRollback bool                `json:"canPrepareRollback"`
	CanReadLogs        bool                `json:"canReadLogs"`
	CanManageService   bool                `json:"canManageService"`
	CanReadRuntime     bool                `json:"canReadRuntime"`

	Revision              *int64                   `json:"revision"`
	ManifestSHA256        string                   `json:"manifestSha256,omitempty"`
	CurrentArtifactSHA256 string                   `json:"currentArtifactSha256,omitempty"`
	DefinitionSHA256      string                   `json:"definitionSha256,omitempty"`
	Steps                 []projectservicejob.Step `json:"steps"`
}

func (a *App) projectServiceViews(ctx context.Context, u *identity.User, ip string, h projectrelease.ServiceHistory) ([]projectServiceView, error) {
	out := []projectServiceView{}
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
		v := projectServiceView{ID: r.ID, PlanID: r.PlanID, ReviewID: r.ReviewID, SnapshotSHA256: r.SnapshotSHA256, State: r.State, Reason: r.Reason, CreatedAt: r.CreatedAt, QueueUntil: r.QueueUntil, StartedAt: r.StartedAt, Deadline: r.Deadline, EndedAt: r.EndedAt, Asset: asset, Redacted: asset == nil}
		v.CanStart = asset != nil && h.CanCreate && r.ActorID == u.ID && r.State == projectrunner.Queued && h.Now.Before(r.QueueUntil)
		v.CanCancel = asset != nil && (r.ActorID == u.ID || h.Owner) && (r.State == projectrunner.Queued || r.State == projectrunner.Running)
		v.CanReconcile = asset != nil && h.CanOperate && r.State == projectrunner.Unknown
		v.CanPrepareRollback = asset != nil && h.CanRollback && r.State == projectrunner.Succeeded
		v.CanReadLogs = asset != nil && h.CanOperate && (r.State == projectrunner.Succeeded || r.State == projectrunner.Failed)
		if v.CanReadLogs && r.Receipt != nil {
			if err := a.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_service_instances i WHERE i.project_id=$1 AND i.unit_id=$2 AND i.asset_id=$3 AND i.revision=$4 AND i.definition_sha256=$5 AND NOT i.quarantined AND NOT EXISTS(SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id))`, r.ProjectID, r.UnitID, r.AssetID, r.Receipt.Revision, r.Receipt.DefinitionSHA256).Scan(&v.CanReadLogs); err != nil {
				return nil, err
			}
		} else {
			v.CanReadLogs = false
		}
		v.CanReadRuntime = v.CanReadLogs
		v.CanManageService = asset != nil && h.CanOperate && (r.State == projectrunner.Succeeded || r.State == projectrunner.Failed)
		if r.Scope.EnvironmentOnly {
			v.CanPrepareRollback = false
			v.CanManageService = false
			v.CanReadLogs = false
			v.CanReadRuntime = false
			if asset != nil && r.Receipt != nil && r.Request != nil && r.State == projectrunner.Succeeded {
				v.PreparedExecutable = r.Request.PreparedExecutable(r.Scope)
			}
		}
		if asset != nil && r.Receipt != nil {
			v.Retention = r.Receipt.Retention
			revision := r.Receipt.Revision
			v.Revision = &revision
			v.ManifestSHA256 = r.Receipt.ManifestSHA256
			v.CurrentArtifactSHA256 = r.Receipt.CurrentArtifactSHA256
			v.DefinitionSHA256 = r.Receipt.DefinitionSHA256
			v.Steps = r.Receipt.Steps
		}
		out = append(out, v)
	}
	return out, nil
}
func (a *App) routesProjectServiceRuns(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	a.routesProjectServiceOperations(h)
	a.routesProjectServiceRollback(h)
	a.routesProjectServiceLogs(h)
	a.routesProjectServiceRuntime(h)
	a.routesProjectServicePreflight(h)
	service := projectrelease.New(a.db)
	path := "/api/projects/{id}/plans/{planId}/service-runs"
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
		var history projectrelease.ServiceHistory
		var views []projectServiceView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			history, e = a.projectServiceStore("", "").History(ctx, u.ID, r.PathValue("id"), r.PathValue("planId"), page)
			if e != nil {
				return e
			}
			views, e = a.projectServiceViews(ctx, u, sourceIP(r), history)
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"items": views, "total": history.Total, "pageSize": 25, "canCreate": history.CanCreate, "maxCount": projectrelease.MaxServiceRuns})
		return nil
	})
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in projectrelease.ServiceRunInput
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
		target, err := a.connectivity.ResolveAgentService(r.Context(), in.AssetID, r.PathValue("id"), unit)
		if err != nil {
			return err
		}
		out, err := a.projectServiceStore(requestID(r), sourceIP(r)).Create(r.Context(), u.ID, r.PathValue("id"), r.PathValue("planId"), in, serviceTarget(target), projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]string{"id": out.ID})
		return nil
	})
	h("GET /api/projects/{id}/service-runs/{runId}", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var history projectrelease.ServiceHistory
		var views []projectServiceView
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			history, e = a.projectServiceStore("", "").Detail(ctx, u.ID, r.PathValue("id"), r.PathValue("runId"))
			if e != nil {
				return e
			}
			views, e = a.projectServiceViews(ctx, u, sourceIP(r), history)
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, struct {
			projectServiceView
			Events []projectrelease.ServiceEvent `json:"events"`
		}{views[0], history.Events})
		return nil
	})
	for _, action := range []string{"start", "cancel", "reconcile"} {
		h("POST /api/projects/{id}/service-runs/{runId}/"+action, func(w http.ResponseWriter, r *http.Request) error {
			u, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			var empty struct{}
			if err = decode(w, r, &empty); err != nil {
				return err
			}
			if action == "start" {
				err = a.runProjectServices(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), sourceIP(r), requestID(r))
			} else if action == "reconcile" {
				err = a.reconcileProjectServices(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), sourceIP(r), requestID(r))
			} else {
				err = a.projectServiceStore(requestID(r), sourceIP(r)).Cancel(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r))))
			}
			if err != nil {
				return err
			}
			w.WriteHeader(204)
			return nil
		})
	}
}
