CREATE TABLE release_file_instances (
 project_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 asset_id uuid NOT NULL REFERENCES assets(id),
 runner_id uuid NOT NULL REFERENCES agent_gateway_configs(id),
 revision bigint NOT NULL DEFAULT 0 CHECK(revision BETWEEN 0 AND 128),
 lease_epoch bigint NOT NULL DEFAULT 0 CHECK(lease_epoch>=0),
 quarantined boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(unit_id,asset_id),
 UNIQUE(project_id,unit_id,asset_id),
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id)
);
CREATE TABLE release_file_runs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 review_id uuid REFERENCES release_plan_reviews(id),
 actor_id uuid NOT NULL REFERENCES users(id),
 idempotency_key uuid NOT NULL,
 snapshot_sha256 text NOT NULL CHECK(snapshot_sha256 ~ '^[0-9a-f]{64}$'),
 request_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
 step_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
 state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','succeeded','cancelled','unknown')),
 reason text NOT NULL DEFAULT '' CHECK(reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','queue_expired','dispatch_result_unknown','restored_requires_review')),
 claim_token uuid,
 request jsonb,
 request_sha256 text,
 receipt jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 queue_until timestamptz NOT NULL DEFAULT (now()+interval '15 minutes'),
 started_at timestamptz,
 deadline timestamptz,
 ended_at timestamptz,
 FOREIGN KEY(project_id,unit_id,asset_id) REFERENCES release_file_instances(project_id,unit_id,asset_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id),
 UNIQUE(project_id,actor_id,idempotency_key),
 CHECK(request IS NULL OR (jsonb_typeof(request)='object' AND octet_length(request::text)<=16384)),
 CHECK(receipt IS NULL OR (jsonb_typeof(receipt)='object' AND octet_length(receipt::text)<=16384)),
 CHECK((state IN ('queued','cancelled') AND request IS NULL AND request_sha256 IS NULL AND claim_token IS NULL AND started_at IS NULL AND deadline IS NULL)
    OR (state IN ('running','succeeded','unknown') AND request IS NOT NULL AND request_sha256 IS NOT NULL AND request_sha256 ~ '^[0-9a-f]{64}$' AND claim_token IS NOT NULL AND started_at IS NOT NULL AND deadline IS NOT NULL AND deadline>started_at)),
 CHECK((state IN ('queued','running') AND ended_at IS NULL) OR (state NOT IN ('queued','running') AND ended_at IS NOT NULL)),
 CHECK((state='succeeded' AND receipt IS NOT NULL) OR (state<>'succeeded' AND receipt IS NULL))
);
CREATE UNIQUE INDEX release_file_active_asset ON release_file_runs(asset_id) WHERE state IN ('queued','running','unknown');
CREATE INDEX release_file_runs_plan ON release_file_runs(project_id,plan_id,created_at DESC);
CREATE INDEX release_file_runs_expiry ON release_file_runs(state,queue_until,deadline) WHERE state IN ('queued','running');
CREATE TABLE release_file_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 run_id uuid NOT NULL REFERENCES release_file_runs(id),
 from_state text NOT NULL CHECK(from_state IN ('','queued','running')),
 to_state text NOT NULL CHECK(to_state IN ('queued','running','succeeded','cancelled','unknown')),
 reason text NOT NULL CHECK(reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','queue_expired','dispatch_result_unknown','restored_requires_review')),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX release_file_events_run ON release_file_events(run_id,id);
UPDATE instance_state SET schema_version=129;
