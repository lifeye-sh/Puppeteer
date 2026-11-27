CREATE TABLE release_probe_runs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 snapshot_sha256 text NOT NULL,
 actor_id uuid NOT NULL,
 idempotency_key uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 queue_until timestamptz NOT NULL DEFAULT clock_timestamp()+interval '10 minutes',
 UNIQUE(project_id,actor_id,idempotency_key),
 UNIQUE(id,project_id,plan_id),
 FOREIGN KEY(plan_id,project_id,snapshot_sha256) REFERENCES release_plans(id,project_id,snapshot_sha256),
 CHECK(queue_until>created_at)
);
CREATE INDEX release_probe_runs_plan ON release_probe_runs(plan_id,created_at DESC,id);
CREATE TABLE release_probe_steps (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 run_id uuid NOT NULL UNIQUE,
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 request_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
 target_os text NOT NULL CHECK(target_os IN ('linux','windows')),
 target_arch text NOT NULL CHECK(target_arch IN ('amd64','arm64')),
 state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','succeeded','failed','cancelled','unknown')),
 reason text NOT NULL DEFAULT '' CHECK(reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','dispatch_result_unknown','queue_expired','restored_requires_review','probe_failed','permission_denied','unsupported')),
 lease_epoch bigint NOT NULL DEFAULT 0 CHECK(lease_epoch IN (0,1)),
 claim_token uuid,
 request jsonb,
 request_sha256 text,
 receipt jsonb,
 receipt_sha256 text,
 started_at timestamptz,
 deadline timestamptz,
 ended_at timestamptz,
 FOREIGN KEY(run_id,project_id,plan_id) REFERENCES release_probe_runs(id,project_id,plan_id),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id),
 CHECK(request IS NULL OR (jsonb_typeof(request)='object' AND octet_length(request::text)<=16384)),
 CHECK(receipt IS NULL OR (jsonb_typeof(receipt)='object' AND octet_length(receipt::text)<=16384)),
 CHECK((state IN ('queued','cancelled') AND lease_epoch=0 AND claim_token IS NULL AND request IS NULL AND request_sha256 IS NULL AND started_at IS NULL AND deadline IS NULL)
    OR (state IN ('running','succeeded','failed','unknown') AND lease_epoch=1 AND claim_token IS NOT NULL AND request IS NOT NULL AND request_sha256 IS NOT NULL AND request_sha256 ~ '^[0-9a-f]{64}$' AND started_at IS NOT NULL AND deadline IS NOT NULL AND deadline>started_at)),
 CHECK((state IN ('queued','running') AND ended_at IS NULL) OR (state NOT IN ('queued','running') AND ended_at IS NOT NULL)),
 CHECK((state IN ('succeeded','failed') AND receipt IS NOT NULL AND receipt_sha256 IS NOT NULL AND receipt_sha256 ~ '^[0-9a-f]{64}$')
    OR (state NOT IN ('succeeded','failed') AND receipt IS NULL AND receipt_sha256 IS NULL))
);
-- Cross-project exclusion. Unknown operations keep the reservation until a
-- separately authorized reconciliation workflow exists; expiry never requeues.
CREATE UNIQUE INDEX release_probe_active_asset ON release_probe_steps(asset_id) WHERE state IN ('queued','running','unknown');
CREATE INDEX release_probe_steps_deadline ON release_probe_steps(deadline) WHERE state='running';
CREATE TABLE release_probe_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 run_id uuid NOT NULL REFERENCES release_probe_runs(id),
 from_state text NOT NULL CHECK(from_state IN ('','queued','running')),
 to_state text NOT NULL CHECK(to_state IN ('queued','running','succeeded','failed','cancelled','unknown')),
 reason text NOT NULL CHECK(reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','dispatch_result_unknown','queue_expired','restored_requires_review','probe_failed','permission_denied','unsupported')),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX release_probe_events_run ON release_probe_events(run_id,id);
UPDATE instance_state SET schema_version=123;
