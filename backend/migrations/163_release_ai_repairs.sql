CREATE TABLE release_ai_repairs (
 id uuid PRIMARY KEY,
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 actor_id uuid NOT NULL REFERENCES users(id),
 source_ip inet NOT NULL,
 auto_apply boolean NOT NULL DEFAULT false,
 worker_attempts integer NOT NULL DEFAULT 0 CHECK(worker_attempts BETWEEN 0 AND 3),
 next_attempt timestamptz NOT NULL DEFAULT clock_timestamp(),
 worker_done boolean NOT NULL DEFAULT false,
 source_run_id uuid NOT NULL,
 source_kind text NOT NULL CHECK(source_kind IN ('files','systemd','windows-service')),
 source_state text NOT NULL CHECK(source_state IN ('unknown','failed')),
 source_reason text NOT NULL,
 prompt text NOT NULL CHECK(octet_length(prompt) BETWEEN 1 AND 4096),
 snapshot_sha256 text NOT NULL CHECK(snapshot_sha256 ~ '^[a-f0-9]{64}$'),
 allowed_action text NOT NULL CHECK(allowed_action IN ('advice','reconcile_receipt','restart_service')),
 review_id uuid REFERENCES release_plan_reviews(id),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 expires_at timestamptz NOT NULL DEFAULT clock_timestamp()+interval '30 minutes',
 state text NOT NULL DEFAULT 'awaiting_model' CHECK(state IN ('awaiting_model','ready','change_required','dismissed','cancelled','dispatched','plan_created')),
 turn_id uuid UNIQUE,
 model text,
 model_output text CHECK(octet_length(model_output) BETWEEN 1 AND 1024),
 decision jsonb,
 change_plan_id uuid,
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id),
 FOREIGN KEY(change_plan_id,project_id) REFERENCES release_plans(id,project_id),
 CHECK((turn_id IS NULL)=(decision IS NULL)),
 CHECK((turn_id IS NULL)=(model IS NULL)),
 CHECK((turn_id IS NULL)=(model_output IS NULL)),
 CHECK(decision IS NULL OR jsonb_typeof(decision)='object' AND octet_length(decision::text)<1024),
 CHECK((change_plan_id IS NOT NULL)=(state='plan_created'))
);
CREATE UNIQUE INDEX release_ai_repairs_open ON release_ai_repairs(plan_id,source_run_id)
 WHERE state IN ('awaiting_model','ready');
CREATE INDEX release_ai_repairs_history ON release_ai_repairs(plan_id,created_at DESC);
CREATE INDEX release_ai_repairs_due ON release_ai_repairs(next_attempt,id) WHERE auto_apply AND NOT worker_done AND worker_attempts<3;
CREATE INDEX release_ai_repair_audit ON operation_logs ((details->>'repairId'),created_at) WHERE action LIKE 'project.ai-repair.%';
UPDATE instance_state SET schema_version=163;
