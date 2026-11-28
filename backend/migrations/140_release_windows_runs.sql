ALTER TABLE release_asset_reservations DROP CONSTRAINT release_asset_reservations_kind_check;
ALTER TABLE release_asset_reservations ADD CONSTRAINT release_asset_reservations_kind_check
 CHECK(kind IN ('files','systemd','systemd-operation','windows-service'));
CREATE TABLE release_windows_runs (
 id uuid PRIMARY KEY,
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 actor_id uuid NOT NULL REFERENCES users(id),
 review_id uuid REFERENCES release_plan_reviews(id),
 idempotency_key uuid NOT NULL,
 scope jsonb NOT NULL,
 preparation jsonb NOT NULL,
 prepared jsonb,
 receipt jsonb,
 state text NOT NULL DEFAULT 'running' CHECK(state IN ('running','unknown','succeeded','failed','cancelled')),
 reason text NOT NULL DEFAULT '',
 started_at timestamptz NOT NULL,
 deadline timestamptz NOT NULL CHECK(deadline>started_at),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,actor_id,idempotency_key),
 FOREIGN KEY(project_id,unit_id,asset_id) REFERENCES release_service_instances(project_id,unit_id,asset_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id),
 CHECK(jsonb_typeof(scope)='object' AND octet_length(scope::text)<=4096),
 CHECK(jsonb_typeof(preparation)='object' AND octet_length(preparation::text)<=16384),
 CHECK(prepared IS NULL OR (jsonb_typeof(prepared)='object' AND octet_length(prepared::text)<=8192)),
 CHECK((state IN ('succeeded','failed','cancelled'))=(receipt IS NOT NULL)),
 CHECK(receipt IS NULL OR (jsonb_typeof(receipt)='object' AND octet_length(receipt::text)<=16384))
);
CREATE INDEX release_windows_runs_history ON release_windows_runs(project_id,plan_id,started_at DESC,id DESC);
CREATE TRIGGER release_windows_reservation AFTER INSERT OR UPDATE OF state ON release_windows_runs FOR EACH ROW EXECUTE FUNCTION release_reserve_asset('windows-service');
CREATE INDEX release_windows_runs_expiry ON release_windows_runs(deadline,id) WHERE state='running';
ALTER TABLE notification_events DROP CONSTRAINT notification_events_project_run,
 ADD COLUMN project_windows_run_id uuid REFERENCES release_windows_runs(id),
 ADD CONSTRAINT notification_events_project_run CHECK (
 (num_nonnulls(project_file_run_id,project_service_run_id,project_windows_run_id)=0 AND event_type NOT LIKE 'project.release.%')
 OR (num_nonnulls(project_file_run_id,project_service_run_id,project_windows_run_id)=1
 AND request_id IS NULL AND database_order_id IS NULL AND system_event_id IS NULL
 AND event_type IN ('project.release.succeeded','project.release.failed','project.release.unknown','project.release.cancelled')));
CREATE INDEX notification_events_project_windows ON notification_events(project_windows_run_id) WHERE project_windows_run_id IS NOT NULL;
UPDATE instance_state SET schema_version=140;
