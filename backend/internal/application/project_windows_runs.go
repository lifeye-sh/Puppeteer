package application

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
)

func (a *App) windowsRunStore(r *http.Request) *projectrelease.ServiceRunStore {
	return a.windowsStore(requestID(r), sourceIP(r))
}
func (a *App) windowsStore(request, ip string) *projectrelease.ServiceRunStore {
	return projectrelease.NewServiceRunStore(a.db, func(c context.Context, e projectrelease.ServiceAudit) error {
		detail := map[string]string{"projectId": e.ProjectID, "runId": e.RunID, "fromState": e.FromState, "toState": e.ToState}
		if e.OperationID != "" {
			detail["operationId"] = e.OperationID
			return a.audit.Detail(c, e.ActorID, e.Action, request, ip, detail)
		}
		if err := a.audit.Detail(c, e.ActorID, e.Action, request, ip, detail); err != nil {
			return err
		}
		return a.enqueueProjectRelease(c, "windows-service", e.ProjectID, e.RunID, e.FromState, e.ToState)
	})
}

func (a *App) routesProjectWindowsRuns(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	a.routesWindowsOperations(h)
	const path = "/api/projects/{id}/plans/{planId}/windows-runs"
	h("GET "+path, a.listWindowsRuns)
	h("GET /api/projects/{id}/windows-runs/{runId}/runtime", a.readWindowsRuntime)
	h("GET /api/projects/{id}/windows-runs/{runId}/logs", a.readWindowsLogs)
	h("POST "+path, func(w http.ResponseWriter, r *http.Request) error {
		u, e := a.require(r, "project.manage")
		if e != nil {
			return e
		}
		var in projectrelease.ServiceRunInput
		if e = decode(w, r, &in); e != nil {
			return e
		}
		projectID, planID := r.PathValue("id"), r.PathValue("planId")
		auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
		store := a.windowsRunStore(r)
		var existing string
		if e = a.db.Within(r.Context(), func(c context.Context) error {
			var err error
			existing, err = store.ExistingWindows(c, u.ID, projectID, planID, in, auth)
			return err
		}); e != nil {
			return e
		}
		if existing != "" {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]string{"id": existing})
			return nil
		}
		select {
		case a.projectFileSlots <- struct{}{}:
			defer func() { <-a.projectFileSlots }()
		default:
			return fault.Conflict
		}
		var unit string
		svc := projectrelease.New(a.db)
		if e = a.db.Within(r.Context(), func(c context.Context) error {
			if e := svc.ValidatePlanReview(c, u.ID, projectID, planID, in.ReviewID, auth); e != nil {
				return e
			}
			plan, e := svc.ReleasePlan(c, u.ID, projectID, planID)
			if e != nil {
				return e
			}
			if plan.SnapshotSHA256 != in.SnapshotSHA256 {
				return fault.Conflict
			}
			unit = plan.UnitID
			for _, t := range plan.Snapshot.Targets {
				if t.AssetID == strings.ToLower(in.AssetID) {
					return nil
				}
			}
			return fault.Invalid
		}); e != nil {
			return e
		}
		target, e := a.windowsRunTarget(r.Context(), strings.ToLower(in.AssetID), projectID, unit)
		if e != nil {
			return windowsTargetError(e)
		}
		d, e := store.StartWindows(r.Context(), u.ID, projectID, planID, in, projectrelease.WindowsPlanTarget{RunnerID: target.AgentID, Platform: target.Capability.Platform, Scope: target.Scope, ExecutionAllowed: !target.Scope.EnvironmentOnly(), RetentionSupported: target.RetentionSupported}, auth, a.config.VaultKey)
		if e != nil {
			return e
		}
		if d.Artifact != nil {
			defer clear(d.Artifact)
			defer clear(d.Request.Program.Environment)
			if e = a.applyWindowsRun(r.Context(), store, auth, target, d); e != nil {
				cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if lost := store.WindowsLost(cleanup, d.Run); lost != nil {
					return errors.Join(e, lost)
				}
				// Return the durable ID even if the response was lost at the Agent.
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]string{"id": d.Run.ID})
		return nil
	})
	for _, action := range []string{"cancel", "reconcile"} {
		h("POST /api/projects/{id}/windows-runs/{runId}/"+action, func(w http.ResponseWriter, r *http.Request) error {
			u, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			var empty struct{}
			if e = decode(w, r, &empty); e != nil {
				return e
			}
			s := a.windowsRunStore(r)
			auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
			if action == "cancel" {
				e = s.StopWindows(r.Context(), u.ID, r.PathValue("id"), r.PathValue("runId"), auth)
			} else {
				e = a.reconcileWindowsRun(r.Context(), s, u.ID, r.PathValue("id"), r.PathValue("runId"), auth)
			}
			if e != nil {
				return e
			}
			w.WriteHeader(204)
			return nil
		})
	}
}

func windowsTargetError(e error) error {
	if windowsCapabilityUnavailable(e) {
		return fault.Conflict
	}
	return e
}
func (a *App) windowsRunTarget(ctx context.Context, asset, project, unit string) (connectivity.AgentWindowsExecutionTarget, error) {
	base, err := a.connectivity.ResolveAgentWindowsPreparation(ctx, asset, project, unit)
	t := connectivity.AgentWindowsExecutionTarget{AgentWindowsPreparationTarget: base}
	if err != nil || base.Scope.EnvironmentOnly() {
		return t, err
	}
	return t, a.connectivity.CheckAgentWindowsExecution(ctx, t)
}

func (a *App) applyWindowsRun(ctx context.Context, s *projectrelease.ServiceRunStore, auth projectrelease.ReviewAuthorize, t connectivity.AgentWindowsExecutionTarget, d projectrelease.WindowsDispatch) error {
	r := d.Run
	diagnose := func(stage string, err error) error {
		slog.Debug("Windows release stage", "runId", r.ID, "stage", stage, "result", projectwindowsjob.DiagnosticClass(err))
		return err
	}
	with := func(c context.Context, fn func(context.Context, projectrelease.WindowsRun) error) error {
		return s.WithWindowsRun(c, r.ActorID, r.ProjectID, r.ID, false, auth, fn)
	}
	guard := func(c context.Context) error {
		return with(c, func(context.Context, projectrelease.WindowsRun) error { return nil })
	}
	raw, e := a.connectivity.PrepareAgentWindowsService(ctx, t.AgentWindowsPreparationTarget, d.Request, d.Artifact, guard)
	if diagnose("prepare", e) != nil {
		return e
	}
	rc, e := projectwindowsjob.DecodePreparedReceipt(raw, r.Scope, d.Request)
	if diagnose("prepare_receipt", e) != nil {
		return e
	}
	if r.Scope.EnvironmentOnly() {
		return with(ctx, func(c context.Context, locked projectrelease.WindowsRun) error {
			return s.FinishWindowsEnvironment(c, locked, d.Request, raw)
		})
	}
	p, e := rc.Execution(d.Request, r.Scope)
	if diagnose("execution_binding", e) != nil {
		return e
	}
	if e = with(ctx, func(c context.Context, locked projectrelease.WindowsRun) error {
		return s.MarkWindowsPrepared(c, locked, p)
	}); diagnose("persist_preparation", e) != nil {
		return e
	}
	scopeSHA, _ := r.Scope.Digest()
	m := projectwindowsjob.ExecutionMessage{Type: projectwindowsjob.ExecutionStream, ConnectionEpoch: t.ConnectionEpoch, ScopeSHA256: scopeSHA, QueryID: uuid.NewString(), Request: p, IssuedAt: d.Request.Files.IssuedAt, Deadline: d.Request.Files.Deadline}
	raw, e = a.connectivity.DispatchAgentWindowsExecution(ctx, t, m, guard)
	if diagnose("execute", e) != nil {
		return e
	}
	return diagnose("persist_execution", with(ctx, func(c context.Context, locked projectrelease.WindowsRun) error {
		return s.FinishWindows(c, r.ActorID, locked, m, raw)
	}))
}

func (a *App) reconcileWindowsRun(ctx context.Context, s *projectrelease.ServiceRunStore, actor, projectID, id string, auth projectrelease.ReviewAuthorize) error {
	return a.checkWindowsRecovery(ctx, s, actor, projectID, id, auth, false)
}

func (a *App) checkWindowsRecovery(ctx context.Context, s *projectrelease.ServiceRunStore, actor, projectID, id string, auth projectrelease.ReviewAuthorize, readOnly bool) error {
	with := func(c context.Context, fn func(context.Context, projectrelease.WindowsRun) error) error {
		return s.WithWindowsRun(c, actor, projectID, id, true, auth, fn)
	}
	var r projectrelease.WindowsRun
	if e := with(ctx, func(_ context.Context, v projectrelease.WindowsRun) error { r = v; return nil }); e != nil {
		return e
	}
	t, e := a.windowsRunTarget(ctx, r.AssetID, projectID, r.UnitID)
	if e != nil {
		return windowsTargetError(e)
	}
	if t.Scope != r.Scope {
		return fault.Conflict
	}
	guard := func(c context.Context) error {
		return with(c, func(context.Context, projectrelease.WindowsRun) error { return nil })
	}
	now := time.Now().UTC()
	if now.Before(r.Preparation.Files.Deadline) {
		return fault.Conflict
	}
	scopeSHA, _ := r.Scope.Digest()
	// A never-admitted execution (including an undelivered preparation) can be
	// fenced by the remote journal. Its receipt leaves instance revision intact.
	abandon := func() error {
		if readOnly {
			return fault.Conflict
		}
		now := time.Now().UTC()
		q := projectwindowsjob.PreparationControl{Type: projectwindowsjob.PreparationAbandonStream, ConnectionEpoch: t.ConnectionEpoch, ScopeSHA256: scopeSHA, QueryID: uuid.NewString(), Query: r.Preparation, IssuedAt: now, Deadline: now.Add(15 * time.Second)}
		raw, e := a.connectivity.ControlAgentWindowsPreparation(ctx, t.AgentWindowsPreparationTarget, q, guard)
		if e != nil {
			return e
		}
		return with(ctx, func(c context.Context, v projectrelease.WindowsRun) error {
			return s.AbandonWindows(c, actor, v, q, raw)
		})
	}
	if r.Scope.EnvironmentOnly() {
		q := projectwindowsjob.PreparationControl{Type: projectwindowsjob.PreparationStatusStream, ConnectionEpoch: t.ConnectionEpoch, ScopeSHA256: scopeSHA, QueryID: uuid.NewString(), Query: r.Preparation, IssuedAt: now, Deadline: now.Add(15 * time.Second)}
		raw, err := a.connectivity.ControlAgentWindowsPreparation(ctx, t.AgentWindowsPreparationTarget, q, guard)
		if err == nil {
			rc, err := projectwindowsjob.DecodePreparationControlReceipt(raw, r.Scope, q)
			if err != nil {
				return err
			}
			if rc.Status.State == "ready" {
				return with(ctx, func(c context.Context, v projectrelease.WindowsRun) error {
					return s.RecoverWindowsEnvironment(c, actor, v, q, raw)
				})
			}
		}
		return abandon()
	}
	if r.Prepared == nil {
		return abandon()
	}
	message := func(kind string) projectwindowsjob.ExecutionMessage {
		now := time.Now().UTC()
		return projectwindowsjob.ExecutionMessage{Type: kind, ConnectionEpoch: t.ConnectionEpoch, ScopeSHA256: scopeSHA, QueryID: uuid.NewString(), Request: *r.Prepared, IssuedAt: now, Deadline: now.Add(15 * time.Second)}
	}
	m := message(projectwindowsjob.ExecutionStatusStream)
	raw, e := a.connectivity.DispatchAgentWindowsExecution(ctx, t, m, guard)
	if e != nil {
		return abandon()
	}
	rc, e := projectwindowsjob.DecodeExecutionReceipt(raw, r.Scope, m)
	if e != nil {
		return e
	}
	if rc.State == projectrunner.Unknown {
		if readOnly {
			return fault.Conflict
		}
		m = message(projectwindowsjob.ExecutionResolveStream)
		raw, e = a.connectivity.DispatchAgentWindowsExecution(ctx, t, m, guard)
		if e != nil {
			return e
		}
	}
	return with(ctx, func(c context.Context, v projectrelease.WindowsRun) error {
		return s.FinishWindows(c, actor, v, m, raw)
	})
}

type windowsRunView struct {
	CanPrepareRollback  bool                     `json:"canPrepareRollback"`
	PreparedExecutable  string                   `json:"preparedExecutable,omitempty"`
	Steps               []projectwindowsjob.Step `json:"steps,omitempty"`
	Retention           string                   `json:"retention,omitempty"`
	Revision            *int64                   `json:"revision,omitempty"`
	CurrentSHA256       string                   `json:"currentSha256,omitempty"`
	UpdatedAt           time.Time                `json:"updatedAt"`
	ID                  string                   `json:"id"`
	Asset               *projectTargetAsset      `json:"asset"`
	State               string                   `json:"state"`
	Reason              string                   `json:"reason"`
	StartedAt           time.Time                `json:"startedAt"`
	Deadline            time.Time                `json:"deadline"`
	ExecutionPrepared   bool                     `json:"executionPrepared"`
	CanCancel           bool                     `json:"canCancel"`
	CanReconcile        bool                     `json:"canReconcile"`
	CanManageOperations bool                     `json:"canManageOperations"`
	CanReadRuntime      bool                     `json:"canReadRuntime"`
}

func (a *App) listWindowsRuns(w http.ResponseWriter, r *http.Request) error {
	u, e := a.require(r, "project.manage")
	if e != nil {
		return e
	}
	page := 1
	if v := r.URL.Query().Get("page"); v != "" {
		page, e = strconv.Atoi(v)
		if e != nil || page < 1 || page > 40 {
			return fault.Invalid
		}
	}
	projectID, planID := r.PathValue("id"), r.PathValue("planId")
	var runID *string
	if raw := r.URL.Query().Get("runId"); raw != "" {
		if !projectrelease.ValidID(raw) {
			return fault.Invalid
		}
		runID = &raw
	}
	result := []windowsRunView{}
	var total int
	e = a.db.Within(r.Context(), func(c context.Context) error {
		svc := projectrelease.New(a.db)
		plan, e := svc.ReleasePlan(c, u.ID, projectID, planID)
		if e != nil {
			return e
		}
		access, err := svc.EnvironmentAccess(c, u.ID, projectID, plan.Snapshot.Environment.ID)
		if err != nil {
			return err
		}
		const filter = ` WHERE project_id=$1 AND plan_id=$2 AND ($3::uuid IS NULL OR id=$3)`
		if e = a.db.Row(c, `SELECT count(*) FROM release_windows_runs`+filter, projectID, planID, runID).Scan(&total); e != nil {
			return e
		}
		rows, e := a.db.Rows(c, `SELECT id,asset_id,state,reason,started_at,deadline,prepared IS NOT NULL,actor_id,updated_at,coalesce(receipt->'steps','[]'::jsonb),coalesce(receipt->>'retention',''),(receipt->>'revision')::bigint,coalesce(receipt->'current'->>'artifactSha256',''),
        prepared IS NOT NULL AND state IN ('succeeded','failed') AND NOT (scope ? 'runtimeConsumerUnit') AND EXISTS (
            SELECT 1 FROM release_service_instances i WHERE i.project_id=r.project_id AND i.unit_id=r.unit_id AND i.asset_id=r.asset_id
            AND i.scope_sha256=r.receipt->>'scopeSha256' AND i.revision=(r.receipt->>'revision')::bigint AND NOT i.quarantined
            AND NOT EXISTS (SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id)
        ), prepared IS NOT NULL AND state='succeeded' AND NOT (scope ? 'runtimeConsumerUnit') AND EXISTS (
              SELECT 1 FROM release_service_instances i WHERE i.project_id=r.project_id AND i.unit_id=r.unit_id AND i.asset_id=r.asset_id
                AND i.scope_sha256=r.receipt->>'scopeSha256' AND i.revision>(r.receipt->>'revision')::bigint AND NOT i.quarantined
                AND NOT EXISTS (SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=i.asset_id)
            ) FROM release_windows_runs r`+filter+` ORDER BY started_at DESC,id DESC LIMIT 25 OFFSET $4`, projectID, planID, runID, (page-1)*25)
		if e != nil {
			return e
		}
		var assets, actors []string
		for rows.Next() {
			var v windowsRunView
			var asset, actor string
			if e = rows.Scan(&v.ID, &asset, &v.State, &v.Reason, &v.StartedAt, &v.Deadline, &v.ExecutionPrepared, &actor, &v.UpdatedAt, &v.Steps, &v.Retention, &v.Revision, &v.CurrentSHA256, &v.CanReadRuntime, &v.CanPrepareRollback); e != nil {
				rows.Close()
				return e
			}
			assets = append(assets, asset)
			actors = append(actors, actor)
			result = append(result, v)
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return e
		}
		now := time.Now()
		for i := range result {
			v := &result[i]
			if v.State == "running" && !now.Before(v.Deadline) {
				v.State = "unknown"
				v.Reason = "dispatch_result_unknown"
			}
			v.Asset, e = a.visibleWindowsAsset(c, u, assets[i], sourceIP(r))
			if e != nil {
				return e
			}
			v.CanPrepareRollback = v.CanPrepareRollback && v.Asset != nil && access.Deploy && access.Configure && access.Operate && plan.CanEdit
			v.CanManageOperations = v.Asset != nil && access.Operate && v.ExecutionPrepared && (v.State == "succeeded" || v.State == "failed")
			v.CanReadRuntime = v.Asset != nil && access.Operate && v.CanReadRuntime
			if v.Asset == nil {
				v.Reason = ""
				v.ExecutionPrepared = false
				v.Steps = nil
				v.Retention = ""
				v.Revision = nil
				v.CurrentSHA256 = ""
				continue
			}
			v.CanCancel = v.State == "running" && actors[i] == u.ID
			if v.State == "succeeded" && v.Reason == "runtime_package_ready" {
				if e = a.db.Row(c, `SELECT (scope->>'publicationRoot')||chr(92)||'unit-'||unit_id::text||chr(92)||'release-'||(preparation->'files'->'binding'->>'requestId')||chr(92)||'payload'||chr(92)||replace(scope->>'nativeExecutable','/',chr(92)) FROM release_windows_runs WHERE id=$1`, v.ID).Scan(&v.PreparedExecutable); e != nil {
					return e
				}
			}
			v.CanReconcile = access.Operate && v.State == "unknown" && !now.Before(v.Deadline) && v.Reason != "restored_requires_review"
		}
		return nil
	})
	if e != nil {
		return e
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"items": result, "total": total})
	return nil
}
func (a *App) visibleWindowsAsset(ctx context.Context, u *identity.User, id, ip string) (*projectTargetAsset, error) {
	value, e := a.projectTargetAsset(ctx, u, id, ip)
	if errors.Is(e, fault.Denied) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	safe := targetAsset(value)
	return &safe, nil
}
