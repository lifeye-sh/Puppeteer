CREATE TABLE release_desktop_batches (
 plan_id uuid PRIMARY KEY,
 project_id uuid NOT NULL,
 snapshot_sha256 text NOT NULL,
 artifact_sha256 text NOT NULL,
 gate text NOT NULL CHECK(gate IN ('installed','running')),
 product text NOT NULL DEFAULT '',
 expected_version text NOT NULL DEFAULT '',
 scope text NOT NULL DEFAULT '',
 executable_sha256 text NOT NULL DEFAULT '',
 current_group integer NOT NULL DEFAULT 1,
 group_count integer NOT NULL CHECK(group_count BETWEEN 1 AND 100),
 state text NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','completed')),
 version bigint NOT NULL DEFAULT 1,
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE CASCADE
);
CREATE TABLE release_desktop_batch_targets (
 plan_id uuid NOT NULL REFERENCES release_desktop_batches(plan_id) ON DELETE CASCADE,
 asset_id uuid NOT NULL,
 group_number integer NOT NULL,
 group_name text NOT NULL,
 attempt integer NOT NULL DEFAULT 1,
 opened_at timestamptz,
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','failed','succeeded')),
 evidence_id uuid,
 PRIMARY KEY(plan_id,asset_id),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id) ON DELETE CASCADE
);
CREATE TABLE release_desktop_batch_receipts (
 plan_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 attempt integer NOT NULL,
 receipt_id uuid NOT NULL,
 result text NOT NULL,
 sha256 text NOT NULL,
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(plan_id,asset_id,attempt,receipt_id,result),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_desktop_batch_targets(plan_id,asset_id) ON DELETE CASCADE
);
UPDATE instance_state SET schema_version=165;
