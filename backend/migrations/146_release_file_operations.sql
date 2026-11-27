ALTER TABLE release_file_instances ADD COLUMN operation_revision bigint NOT NULL DEFAULT 0 CHECK(operation_revision BETWEEN 0 AND 128);
ALTER TABLE release_asset_reservations DROP CONSTRAINT release_asset_reservations_kind_check;
ALTER TABLE release_asset_reservations ADD CONSTRAINT release_asset_reservations_kind_check
 CHECK(kind IN ('files','systemd','systemd-operation','windows-service','windows-operation','file-operation'));

CREATE TABLE release_file_operations (
 id uuid PRIMARY KEY,
 source_run_id uuid NOT NULL REFERENCES release_file_runs(id),
 project_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 actor_id uuid NOT NULL REFERENCES users(id),
 idempotency_key uuid NOT NULL,
 action text NOT NULL CHECK(action IN ('start','stop','restart')),
 lease_epoch bigint NOT NULL CHECK(lease_epoch>0),
 started_at timestamptz NOT NULL,
 deadline timestamptz NOT NULL CHECK(deadline>started_at),
 state text NOT NULL DEFAULT 'running' CHECK(state IN ('running','unknown','succeeded','failed')),
 reason text NOT NULL DEFAULT '',
 result jsonb CHECK(result IS NULL OR (jsonb_typeof(result)='object' AND octet_length(result::text)<=4096)),
 CHECK((state IN ('succeeded','failed'))=(result IS NOT NULL)),
 FOREIGN KEY(project_id,unit_id,asset_id) REFERENCES release_file_instances(project_id,unit_id,asset_id),
 UNIQUE(project_id,actor_id,idempotency_key)
);
CREATE TRIGGER release_file_op_reserve AFTER INSERT OR UPDATE OF state ON release_file_operations
 FOR EACH ROW EXECUTE FUNCTION release_reserve_asset('file-operation');
CREATE INDEX release_file_op_history ON release_file_operations(source_run_id,started_at DESC);
CREATE INDEX release_file_op_expiry ON release_file_operations(deadline) WHERE state='running';
UPDATE instance_state SET schema_version=146;

