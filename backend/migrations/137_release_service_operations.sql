ALTER TABLE release_service_instances ADD COLUMN operation_revision bigint NOT NULL DEFAULT 0 CHECK(operation_revision BETWEEN 0 AND 128);
ALTER TABLE release_service_runs ADD CONSTRAINT release_service_runs_instance_key UNIQUE(id,project_id,unit_id,asset_id);
ALTER TABLE release_asset_reservations DROP CONSTRAINT release_asset_reservations_kind_check;
ALTER TABLE release_asset_reservations ADD CONSTRAINT release_asset_reservations_kind_check CHECK(kind IN ('files','systemd','systemd-operation'));
CREATE TABLE release_service_operations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 source_run_id uuid NOT NULL,
 actor_id uuid NOT NULL REFERENCES users(id),
 action text NOT NULL CHECK(action IN ('start','stop','restart')),
 idempotency_key uuid NOT NULL,
 request_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
 step_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
 state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','succeeded','failed','cancelled','unknown')),
 reason text NOT NULL DEFAULT '' CHECK(reason IN ('','health_failed','cancelled_before_dispatch','cancel_requested_after_dispatch','queue_expired','dispatch_result_unknown','restored_requires_review')),
 claim_token uuid,
 request jsonb,
 request_sha256 text,
 receipt jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 queue_until timestamptz NOT NULL DEFAULT(now()+interval '15 minutes'),
 started_at timestamptz,
 deadline timestamptz,
 ended_at timestamptz,
 FOREIGN KEY(project_id,unit_id,asset_id) REFERENCES release_service_instances(project_id,unit_id,asset_id),
 FOREIGN KEY(source_run_id,project_id,unit_id,asset_id) REFERENCES release_service_runs(id,project_id,unit_id,asset_id),
 UNIQUE(project_id,actor_id,idempotency_key),
 CHECK(request IS NULL OR (jsonb_typeof(request)='object' AND octet_length(request::text)<=8192)),
 CHECK(receipt IS NULL OR (jsonb_typeof(receipt)='object' AND octet_length(receipt::text)<=16384)),
 CHECK((state IN ('queued','cancelled') AND request IS NULL AND request_sha256 IS NULL AND claim_token IS NULL AND started_at IS NULL AND deadline IS NULL)
    OR (state IN ('running','succeeded','failed','unknown') AND request IS NOT NULL AND request_sha256 ~ '^[0-9a-f]{64}$' AND request_sha256 IS NOT NULL AND claim_token IS NOT NULL AND started_at IS NOT NULL AND deadline IS NOT NULL AND deadline>started_at)),
 CHECK((state IN ('queued','running') AND ended_at IS NULL) OR (state NOT IN ('queued','running') AND ended_at IS NOT NULL)),
 CHECK((state IN ('succeeded','failed') AND receipt IS NOT NULL) OR (state NOT IN ('succeeded','failed') AND receipt IS NULL))
);
CREATE UNIQUE INDEX release_service_operations_active ON release_service_operations(asset_id) WHERE state IN ('queued','running','unknown');
CREATE INDEX release_service_operations_source ON release_service_operations(project_id,source_run_id,created_at DESC,id DESC);
CREATE INDEX release_service_operations_expiry ON release_service_operations(project_id,id) WHERE state IN ('queued','running');
CREATE TRIGGER release_service_operations_reservation AFTER INSERT OR UPDATE OF state ON release_service_operations FOR EACH ROW EXECUTE FUNCTION release_reserve_asset('systemd-operation');
CREATE TABLE release_service_operation_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 operation_id uuid NOT NULL REFERENCES release_service_operations(id),
 from_state text NOT NULL CHECK(from_state IN ('','queued','running','unknown')),
 to_state text NOT NULL CHECK(to_state IN ('queued','running','succeeded','failed','cancelled','unknown')),
 reason text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX release_service_operation_events_operation ON release_service_operation_events(operation_id,id);
UPDATE instance_state SET schema_version=137;
