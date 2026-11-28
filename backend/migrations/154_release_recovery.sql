CREATE TABLE release_recovery_policies (
 plan_id uuid PRIMARY KEY,
 project_id uuid NOT NULL,
 actor_id uuid NOT NULL REFERENCES users(id),
 source_ip inet NOT NULL,
 enabled boolean NOT NULL,
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE CASCADE
);
CREATE TABLE release_recovery_checks (
 plan_id uuid NOT NULL REFERENCES release_recovery_policies(plan_id) ON DELETE CASCADE,
 run_kind text NOT NULL CHECK(run_kind IN ('files','systemd','windows-service')),
 run_id uuid NOT NULL,
 policy_version bigint NOT NULL CHECK(policy_version>0),
 attempts integer NOT NULL CHECK(attempts BETWEEN 1 AND 6),
 outcome text NOT NULL CHECK(outcome IN ('checking','retry','receipt_confirmed','configuration_drift','needs_review')),
 lease uuid NOT NULL,
 next_at timestamptz NOT NULL,
 checked_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(plan_id,run_kind,run_id)
);
CREATE VIEW release_recovery_runs AS
 SELECT 'files'::text AS kind,id,project_id,plan_id,unit_id,asset_id,actor_id,state,reason,deadline FROM release_file_runs
 UNION ALL SELECT 'systemd',id,project_id,plan_id,unit_id,asset_id,actor_id,state,reason,deadline FROM release_service_runs
 UNION ALL SELECT 'windows-service',id,project_id,plan_id,unit_id,asset_id,actor_id,state,reason,deadline FROM release_windows_runs;
CREATE INDEX release_recovery_files_due ON release_file_runs(plan_id,deadline) WHERE state='unknown';
CREATE INDEX release_recovery_services_due ON release_service_runs(plan_id,deadline) WHERE state='unknown';
CREATE INDEX release_recovery_windows_due ON release_windows_runs(plan_id,deadline) WHERE state='unknown';
ALTER TABLE notification_events DROP CONSTRAINT notification_events_project_run,
 ADD CONSTRAINT notification_events_project_run CHECK (
 (num_nonnulls(project_file_run_id,project_service_run_id,project_windows_run_id)=0 AND event_type NOT LIKE 'project.release.%')
 OR (num_nonnulls(project_file_run_id,project_service_run_id,project_windows_run_id)=1
 AND request_id IS NULL AND database_order_id IS NULL AND system_event_id IS NULL
 AND event_type IN ('project.release.succeeded','project.release.failed','project.release.unknown','project.release.cancelled','project.release.attention','project.release.rolled_back')));
UPDATE instance_state SET schema_version=154;
