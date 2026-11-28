package application

import (
	"context"
	"errors"
	"strings"
	"time"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

type repairEvent struct {
	Action string    `json:"action"`
	At     time.Time `json:"at"`
	Result string    `json:"result,omitempty"`
}

func (q repairRequest) evidence(c context.Context, id string) (any, error) {
	if !projectrelease.ValidID(id) {
		return nil, fault.Invalid
	}
	if _, err := q.a.recoveryAccess(c, q.actor, q.project, q.plan, q.ip); err != nil {
		return nil, err
	}
	var modelOutput, prompt, snapshot string
	if err := q.a.db.Row(c, "SELECT prompt,COALESCE(model_output,''),snapshot_sha256 FROM release_ai_repairs WHERE id=$1 AND actor_id=$2 AND project_id=$3 AND plan_id=$4", id, q.actor, q.project, q.plan).Scan(&prompt, &modelOutput, &snapshot); err != nil {
		return nil, err
	}
	rows, err := q.a.db.Rows(c, `SELECT action,created_at,COALESCE(details->>'result','') FROM operation_logs
 WHERE action LIKE 'project.ai-repair.%' AND details->>'repairId'=$1 AND actor_id=$2 ORDER BY created_at,id`, id, q.actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []repairEvent{}
	for rows.Next() {
		var event repairEvent
		if err := rows.Scan(&event.Action, &event.At, &event.Result); err != nil {
			return nil, err
		}
		event.Action = strings.TrimPrefix(event.Action, "project.ai-repair.")
		events = append(events, event)
	}
	return map[string]any{"prompt": prompt, "modelOutput": modelOutput, "snapshotSha256": snapshot, "events": events}, rows.Err()
}

// The Agent still performs its normal ownership, fencing and health checks.
// Recheck the additional AI authority at each dispatch guard, including expiry.
func (q repairRequest) authorization(v repairCase) projectrelease.ReviewAuthorize {
	return func(c context.Context, actor, asset string) error {
		if actor != q.actor || asset != v.Source.Asset {
			return fault.Denied
		}
		if err := q.a.sourceActor(c, actor); err != nil {
			return err
		}
		if e := q.a.aiRepairEnabled(c); e != nil {
			return e
		}
		var active bool
		if err := q.a.db.Row(c, `SELECT EXISTS(SELECT 1 FROM release_ai_repairs WHERE id=$1 AND project_id=$2 AND plan_id=$3 AND actor_id=$4 AND asset_id=$5
   AND state='dispatched' AND allowed_action=$6 AND decision->>'action'=allowed_action AND expires_at>clock_timestamp())`, v.ID, q.project, q.plan, actor, asset, v.Allowed).Scan(&active); err != nil {
			return err
		}
		if !active {
			return fault.Denied
		}
		return q.review(c, v.Review)
	}
}

func (q repairRequest) execute(c context.Context, v repairCase) error {
	var err error
	auth := q.authorization(v)
	if v.Allowed == "reconcile_receipt" {
		if err = q.a.db.Within(c, func(tx context.Context) error { return auth(tx, q.actor, v.Source.Asset) }); err != nil {
			return err
		}
		switch v.Source.Kind {
		case "files":
			err = q.a.confirmAuthorizedProjectFiles(c, q.actor, q.project, v.Source.ID, q.ip, q.request, false, auth)
		case "systemd":
			err = q.a.reconcileAuthorizedProjectServices(c, q.actor, q.project, v.Source.ID, q.ip, q.request, auth)
		case "windows-service":
			err = q.a.checkWindowsRecovery(c, q.a.windowsStore(q.request, q.ip), q.actor, q.project, v.Source.ID, auth, true)
		default:
			return fault.Invalid
		}
	} else if v.Allowed == "restart_service" {
		err = q.restart(c, v, auth)
	} else {
		return fault.Invalid
	}
	result := "response_received"
	if err != nil {
		result = "check_receipt"
	}
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(c), 5*time.Second)
	defer cancel()
	logErr := q.audit(logCtx, v.ID, "attempt_finished", map[string]string{"result": result, "sourceRunId": v.Source.ID})
	return errors.Join(err, logErr)
}

func (q repairRequest) restart(c context.Context, v repairCase, auth projectrelease.ReviewAuthorize) error {
	in := projectrelease.ServiceOperationInput{IdempotencyKey: v.ID, Action: "restart"}
	if v.Source.Kind == "systemd" {
		store := q.a.projectServiceStore(q.request, q.ip)
		op, e := store.CreateOperation(c, q.actor, q.project, v.Source.ID, in, auth)
		if e != nil {
			return e
		}
		switch op.State {
		case projectrunner.Queued:
			return q.a.runAuthorizedServiceOperation(c, q.actor, q.project, op.ID, q.ip, q.request, auth, false)
		case projectrunner.Unknown:
			return q.a.runAuthorizedServiceOperation(c, q.actor, q.project, op.ID, q.ip, q.request, auth, true)
		default:
			return nil
		}
	}
	if v.Source.Kind != "windows-service" {
		return fault.Invalid
	}
	store := q.a.windowsStore(q.request, q.ip)
	op, created, e := store.BeginWindowsOperation(c, q.actor, q.project, v.Source.ID, in, auth, func(tx context.Context, run projectrelease.WindowsRun) error {
		target, e := q.a.connectivity.ResolveAgentWindowsExecution(tx, run.AssetID, q.project, run.UnitID)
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
	if !created {
		if op.State == "unknown" {
			return q.a.applyWindowsOperation(c, q.actor, q.project, op.ID, true, store, auth)
		}
		return nil
	}
	if e = q.a.applyWindowsOperation(c, q.actor, q.project, op.ID, false, store, auth); e != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(c), 5*time.Second)
		defer cancel()
		return errors.Join(e, store.WindowsOperationLost(cleanup, q.project, op.ID))
	}
	return nil
}

func (q repairRequest) newPlan(c context.Context, v repairCase, old projectrelease.ReleasePlanDetail, version string) (string, error) {
	if version == "" {
		version = old.ReleaseVersionID
	}
	if !projectrelease.ValidID(version) {
		return "", fault.Invalid
	}
	if v.State == "plan_created" {
		var createdVersion string
		if err := q.a.db.Row(c, "SELECT release_version_id FROM release_plans WHERE id=$1 AND project_id=$2", v.NewPlan, q.project).Scan(&createdVersion); err != nil {
			return "", err
		}
		if createdVersion != version {
			return "", fault.Conflict
		}
		return v.NewPlan, nil
	}
	if v.State != "change_required" {
		return "", fault.Conflict
	}
	s := projectrelease.New(q.a.db)
	release, e := s.ReleaseVersion(c, q.actor, q.project, version)
	if e != nil {
		return "", e
	}
	in := projectrelease.ReleasePlanInput{Name: "repair-" + v.ID, UnitID: old.UnitID, ReleaseVersionID: version, ManifestSHA256: release.ManifestSHA256, PromotionSourcePlanID: old.PromotionSourcePlanID}
	// Pin the current unit/component/environment through the normal plan creation API.
	e = q.a.db.Row(c, `SELECT u.version,m.version,n.version FROM release_units u JOIN release_components m ON m.id=u.component_id AND m.project_id=u.project_id
 JOIN release_environments n ON n.id=u.environment_id AND n.project_id=u.project_id WHERE u.id=$1 AND u.project_id=$2`, old.UnitID, q.project).Scan(&in.UnitVersion, &in.ComponentVersion, &in.EnvironmentVersion)
	if e != nil {
		return "", e
	}
	p, e := s.CreateReleasePlan(c, q.actor, q.project, in, func(tx context.Context, asset string) error {
		return q.a.projectProbeAuthorization(q.ip)(tx, q.actor, asset)
	})
	if e != nil {
		return "", e
	}
	if _, e = q.a.db.Exec(c, `UPDATE release_ai_repairs SET state='plan_created',change_plan_id=$2 WHERE id=$1`, v.ID, p.ID); e != nil {
		return "", e
	}
	e = q.audit(c, v.ID, "change_plan_created", map[string]string{"changePlanId": p.ID, "snapshotSha256": p.SnapshotSHA256})
	return p.ID, e
}
