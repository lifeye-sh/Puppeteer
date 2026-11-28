CREATE TABLE release_task_bindings (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 actor_id uuid NOT NULL REFERENCES users(id),
 token_sha256 text NOT NULL CHECK(token_sha256 ~ '^[0-9a-f]{64}$'),
 owner text NOT NULL CHECK(owner IN ('manual','platform','system')),
 definition_sha256 text CHECK(definition_sha256 ~ '^[0-9a-f]{64}$'),
 next_at timestamptz,
 current_run uuid,
 last_request_id uuid,
 revoked boolean NOT NULL DEFAULT false,
 queued boolean NOT NULL DEFAULT false,
 last_poll timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,unit_id,asset_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE CASCADE,
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id) ON DELETE CASCADE,
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id)
);
CREATE INDEX release_task_bindings_plan ON release_task_bindings(project_id,plan_id);
CREATE TABLE release_task_occurrences (
 run_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 binding_id uuid NOT NULL REFERENCES release_task_bindings(id) ON DELETE CASCADE,
 scheduled_at timestamptz NOT NULL,
 state text NOT NULL CHECK(state IN ('running','succeeded','failed','timed_out','canceled','unknown','missed','overlap')),
 trigger_kind text NOT NULL CHECK(trigger_kind IN ('manual','system','platform')),
 finished_at timestamptz
);
CREATE INDEX release_task_occurrences_binding ON release_task_occurrences(binding_id,scheduled_at DESC);
ALTER TABLE release_task_archives ADD COLUMN source_binding_id uuid;
UPDATE instance_state SET schema_version=155;
