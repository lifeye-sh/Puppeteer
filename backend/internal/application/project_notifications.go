package application

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/notification"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

// Called after audit in the same state-transition transaction. Restore-induced
// transitions are deliberately silent; restored delivery queues stay quarantined.
func (a *App) enqueueProjectRelease(ctx context.Context, kind, project, run, from, to string) error {
	if from == to || !notification.ProjectReleaseEvent("project.release."+to) {
		return nil
	}
	table := "release_file_runs"
	if kind == "systemd" {
		table = "release_service_runs"
	} else if kind == "windows-service" {
		table = "release_windows_runs"
	} else if kind != "files" {
		return fault.Invalid
	}
	var requester, state, reason string
	if e := a.db.Row(ctx, `SELECT actor_id,state,reason FROM `+table+` WHERE id=$1 AND project_id=$2`, run, project).Scan(&requester, &state, &reason); e != nil {
		return e
	}
	if state != to {
		return fault.Conflict
	}
	if reason == "restored_requires_review" {
		return nil
	}
	if err := a.notifications().EnqueueProjectRelease(ctx, kind, run, requester, state); err != nil {
		return err
	}
	if state == "failed" && (reason == "health_failed_rolled_back" || reason == "health_failed_restored") {
		return a.notifications().EnqueueProjectRelease(ctx, kind, run, requester, "rolled_back")
	}
	return nil
}

// Recipient selection is not authorization. Check current rule membership,
// project membership, environment rights and asset visibility for every send.
func (a *App) projectNotificationEligible(ctx context.Context, delivery, user, fileRun, serviceRun, windowsRun string) (bool, error) {
	allowed := false
	err := a.db.Within(ctx, func(c context.Context) error {
		var selected bool
		if e := a.db.Row(c, `SELECT r.enabled AND e.event_type=ANY(r.events) AND d.channel_id=ANY(r.channel_ids) AND ((r.recipient_mode='requester' AND e.actor_id=d.recipient_id) OR (r.recipient_mode='specified' AND d.recipient_id=ANY(r.recipient_ids))) AND d.recipient_id=$2 FROM notification_deliveries d JOIN notification_events e ON e.id=d.event_id JOIN notification_rules r ON r.id=d.rule_id WHERE d.id=$1`, delivery, user).Scan(&selected); e != nil {
			return e
		}
		if !selected {
			return nil
		}
		table, run := "release_file_runs", fileRun
		if serviceRun != "" {
			table, run = "release_service_runs", serviceRun
		} else if windowsRun != "" {
			table, run = "release_windows_runs", windowsRun
		}
		var project, environment, asset string
		if e := a.db.Row(c, `SELECT r.project_id,u.environment_id,r.asset_id FROM `+table+` r JOIN release_units u ON u.id=r.unit_id AND u.project_id=r.project_id WHERE r.id=$1`, run).Scan(&project, &environment, &asset); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).AuthorizeEnvironment(c, user, project, environment, "operate"); e != nil {
			return e
		}
		if e := a.projectProbeAuthorization("")(c, user, asset); e != nil {
			return e
		}
		allowed = true
		return nil
	})
	if errors.Is(err, fault.Denied) || errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return allowed, err
}
