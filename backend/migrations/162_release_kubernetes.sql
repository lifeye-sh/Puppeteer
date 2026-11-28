ALTER TABLE release_units DROP CONSTRAINT release_units_mode_check;
ALTER TABLE release_units ADD CONSTRAINT release_units_mode_check CHECK
 (mode IN ('files','systemd','windows-service','iis-static','iis-aspnet','iis-proxy','task','desktop','docker-compose','windows-container','kubernetes'));

CREATE TABLE release_kubernetes_runs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 cluster_name text NOT NULL,
 namespace text NOT NULL,
 deployment text NOT NULL,
 workload_uid uuid NOT NULL,
 previous_image text NOT NULL,
 previous_marker text NOT NULL,
 rollback_marker uuid NOT NULL DEFAULT gen_random_uuid(),
 started_by uuid NOT NULL REFERENCES users(id),
 state text NOT NULL CHECK (state IN ('prepared','progressing','ready','failed','rollback_pending','rolling_back','rollback_failed','restored','superseded')),
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(plan_id,asset_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE RESTRICT,
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id) ON DELETE RESTRICT
);
CREATE UNIQUE INDEX release_kubernetes_active_workload ON release_kubernetes_runs
 (cluster_name, namespace, deployment) WHERE state IN ('prepared','progressing','rollback_pending','rolling_back');
CREATE TABLE release_kubernetes_attempts (
 plan_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 action text NOT NULL,
 outcome text NOT NULL CHECK (outcome IN ('ok','denied','drift','unavailable')),
 attempted_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(plan_id,asset_id),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id) ON DELETE CASCADE
);
UPDATE instance_state SET schema_version=162;
