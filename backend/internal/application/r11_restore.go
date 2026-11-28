package application

import (
	"context"
	"errors"
	"puppeteer/backend/internal/modules/automation"
	"puppeteer/backend/internal/modules/backup"
	databaseModule "puppeteer/backend/internal/modules/database"
	"puppeteer/backend/internal/modules/files"
	"puppeteer/backend/internal/modules/notification"
	"puppeteer/backend/internal/modules/pki"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/modules/storage"
	"puppeteer/backend/internal/modules/website"
	"puppeteer/backend/internal/platform/jobs"
	"strings"
)

// QuarantineRestoredState is an offline restore workflow, never an HTTP route.
// The caller must validate an isolated staging database before constructing App.
func (a *App) QuarantineRestoredState(ctx context.Context, restoreID string, scope ...string) error {
	if len(scope) > 1 || (len(scope) == 1 && scope[0] != "full" && scope[0] != "control-plane") {
		return errors.New("invalid restore scope")
	}
	var database, schema string
	if e := a.db.Row(ctx, "SELECT current_database(),current_schema()").Scan(&database, &schema); e != nil {
		return e
	}
	if !strings.HasPrefix(database, "nt_restore_") && !strings.HasPrefix(schema, "r01_test_") {
		return errors.New("restore quarantine requires an isolated staging database")
	}
	return a.db.Within(ctx, func(c context.Context) error {
		tag, e := a.db.Exec(c, `INSERT INTO restore_quarantine(id) VALUES($1) ON CONFLICT DO NOTHING`, restoreID)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		for _, step := range []func(context.Context) error{backup.New(a.db).QuarantineRestore, storage.New(a.db).QuarantineRestore, files.New(a.db).QuarantineRestore, a.audit.QuarantineRestore} {
			if e := step(c); e != nil {
				return e
			}
		}
		if len(scope) == 1 && scope[0] == "control-plane" {
			if e := storage.New(a.db).MarkPayloadUnavailable(c); e != nil {
				return e
			}
			if e := a.audit.MarkPayloadUnavailable(c); e != nil {
				return e
			}
		}
		steps := []func(context.Context) error{a.identity.QuarantineRestore, databaseModule.New(a.db).QuarantineRestore, a.sessions.QuarantineRestore, a.system.QuarantineRestore, a.resources.QuarantineRestore, a.connectivity.QuarantineRestore, a.vault.QuarantineRestore, automation.New(a.db).QuarantineRestore, jobs.New(a.db).QuarantineRestore, notification.New(a.db, a.config.VaultKey).QuarantineRestore, pki.New(a.db, a.config.VaultKey).QuarantineRestore, website.New(a.db).QuarantineRestore}
		for _, step := range steps {
			if e := step(c); e != nil {
				return e
			}
		}
		if e := a.aiService().QuarantineRestore(c); e != nil {
			return e
		}
		if e := a.projectProbeStore().QuarantineRestore(c); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).QuarantineTaskBindings(c); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).QuarantinePlanServiceGrants(c); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).PauseRestoredRollouts(c); e != nil {
			return e
		}
		if _, e := a.db.Exec(c, "UPDATE release_desktop_batches SET state='paused',version=version+1 WHERE state='active'"); e != nil {
			return e
		}
		if _, e := a.db.Exec(c, `WITH reset AS (
			UPDATE release_traffic_routes SET version=version+1,state='rolled_back',weight=0,reason='restored_requires_review',
			requester_id=NULL,review_id=NULL,request_ip='',observed_at=NULL,applied_at=NULL WHERE weight>0
			RETURNING id,version,reason,report)
			INSERT INTO release_traffic_events(route_id,version,action,reason,weight,evidence)
			SELECT id,version,'restore',reason,0,report FROM reset`); e != nil {
			return e
		}
		if _, e := a.db.Exec(c, `UPDATE release_ai_repairs SET worker_done=true,expires_at=LEAST(expires_at,clock_timestamp()),
			state=CASE WHEN state='dispatched' THEN state ELSE 'cancelled' END WHERE state IN ('awaiting_model','ready','dispatched')`); e != nil {
			return e
		}
		if _, e := a.db.Exec(c, `UPDATE release_recovery_policies SET enabled=false,version=version+1 WHERE enabled`); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).QuarantinePlanSchedules(c); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).QuarantinePlanWebhooks(c); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).QuarantineReviews(c); e != nil {
			return e
		}
		if _, e := a.db.Exec(c, `DELETE FROM release_desktop_challenges WHERE observed_at IS NULL`); e != nil {
			return e
		}
		if e := a.projectFileStore("", "internal").QuarantineRestore(c); e != nil {
			return e
		}
		if e := a.projectServiceStore("", "internal").QuarantineRestore(c); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).QuarantineBuilds(c); e != nil {
			return e
		}
		if e := projectrelease.New(a.db).QuarantineHostPreparations(c); e != nil {
			return e
		}
		return a.audit.Detail(c, "", "restore.quarantined", restoreID, "local", map[string]string{"restoreId": restoreID})
	})
}
