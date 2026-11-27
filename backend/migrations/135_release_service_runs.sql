CREATE TABLE release_service_instances (
 project_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 asset_id uuid NOT NULL REFERENCES assets(id),
 runner_id uuid NOT NULL REFERENCES agent_gateway_configs(id),
 scope_sha256 text NOT NULL CHECK(scope_sha256 ~ '^[0-9a-f]{64}$'),
 revision bigint NOT NULL DEFAULT 0 CHECK(revision BETWEEN 0 AND 128),
 lease_epoch bigint NOT NULL DEFAULT 0 CHECK(lease_epoch>=0),
 current_artifact_sha256 text NOT NULL DEFAULT '' CHECK(current_artifact_sha256='' OR current_artifact_sha256 ~ '^[0-9a-f]{64}$'),
 definition_sha256 text NOT NULL DEFAULT '' CHECK(definition_sha256='' OR definition_sha256 ~ '^[0-9a-f]{64}$'),
 quarantined boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(unit_id,asset_id),
 UNIQUE(project_id,unit_id,asset_id),
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id)
);
CREATE TABLE release_service_runs (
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
 state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','succeeded','failed','cancelled','unknown')),
 reason text NOT NULL DEFAULT '' CHECK(reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','queue_expired','dispatch_result_unknown','restored_requires_review','health_failed_stopped','health_failed_rolled_back')),
 claim_token uuid,
 scope jsonb NOT NULL CHECK(jsonb_typeof(scope)='object' AND octet_length(scope::text)<=4096),
 request jsonb,
 request_sha256 text,
 receipt jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 queue_until timestamptz NOT NULL DEFAULT (now()+interval '15 minutes'),
 started_at timestamptz,
 deadline timestamptz,
 ended_at timestamptz,
 FOREIGN KEY(project_id,unit_id,asset_id) REFERENCES release_service_instances(project_id,unit_id,asset_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id),
 UNIQUE(project_id,actor_id,idempotency_key),
 CHECK(request IS NULL OR (jsonb_typeof(request)='object' AND octet_length(request::text)<=16384)),
 CHECK(receipt IS NULL OR (jsonb_typeof(receipt)='object' AND octet_length(receipt::text)<=16384)),
 CHECK((state IN ('queued','cancelled') AND request IS NULL AND request_sha256 IS NULL AND claim_token IS NULL AND started_at IS NULL AND deadline IS NULL)
    OR (state IN ('running','succeeded','failed','unknown') AND request IS NOT NULL AND request_sha256 IS NOT NULL AND request_sha256 ~ '^[0-9a-f]{64}$' AND claim_token IS NOT NULL AND started_at IS NOT NULL AND deadline IS NOT NULL AND deadline>started_at)),
 CHECK((state IN ('queued','running') AND ended_at IS NULL) OR (state NOT IN ('queued','running') AND ended_at IS NOT NULL)),
 CHECK((state IN ('succeeded','failed') AND receipt IS NOT NULL) OR (state NOT IN ('succeeded','failed') AND receipt IS NULL))
);
CREATE UNIQUE INDEX release_service_active_asset ON release_service_runs(asset_id) WHERE state IN ('queued','running','unknown');
CREATE INDEX release_service_runs_plan ON release_service_runs(project_id,plan_id,created_at DESC);
CREATE INDEX release_service_runs_expiry ON release_service_runs(state,queue_until,deadline) WHERE state IN ('queued','running');
CREATE TABLE release_service_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 run_id uuid NOT NULL REFERENCES release_service_runs(id),
 from_state text NOT NULL CHECK(from_state IN ('','queued','running','unknown')),
 to_state text NOT NULL CHECK(to_state IN ('queued','running','succeeded','failed','cancelled','unknown')),
 reason text NOT NULL CHECK(reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','queue_expired','dispatch_result_unknown','restored_requires_review','health_failed_stopped','health_failed_rolled_back')),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX release_service_events_run ON release_service_events(run_id,id);
-- A single unique reservation serializes mutating releases across modes and
-- projects. Unknown results retain ownership; read-only probes may coexist.
CREATE TABLE release_asset_reservations (
 asset_id uuid PRIMARY KEY REFERENCES assets(id),
 run_id uuid NOT NULL UNIQUE,
 kind text NOT NULL CHECK(kind IN ('files','systemd'))
);
INSERT INTO release_asset_reservations(asset_id,run_id,kind)
 SELECT asset_id,id,'files' FROM release_file_runs WHERE state IN ('queued','running','unknown');
CREATE FUNCTION release_reserve_asset() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.state IN ('queued','running','unknown') THEN
  INSERT INTO release_asset_reservations(asset_id,run_id,kind) VALUES(NEW.asset_id,NEW.id,TG_ARGV[0])
   ON CONFLICT(asset_id) DO UPDATE SET run_id=EXCLUDED.run_id WHERE release_asset_reservations.run_id=EXCLUDED.run_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'asset already reserved' USING ERRCODE='23505'; END IF;
 ELSE
  DELETE FROM release_asset_reservations WHERE asset_id=NEW.asset_id AND run_id=NEW.id;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER release_file_reservation AFTER INSERT OR UPDATE OF state ON release_file_runs FOR EACH ROW EXECUTE FUNCTION release_reserve_asset('files');
CREATE TRIGGER release_service_reservation AFTER INSERT OR UPDATE OF state ON release_service_runs FOR EACH ROW EXECUTE FUNCTION release_reserve_asset('systemd');
ALTER TABLE release_service_runs ADD CONSTRAINT release_service_runs_project_key UNIQUE(id,project_id);
ALTER TABLE release_plans
 ADD COLUMN service_rollback_run_id uuid,
 ADD COLUMN service_rollback_actor_id uuid REFERENCES users(id),
 ADD COLUMN service_rollback_key uuid,
 ADD COLUMN service_rollback_unit_version bigint,
 ADD CONSTRAINT release_plans_service_rollback_run FOREIGN KEY(service_rollback_run_id,project_id) REFERENCES release_service_runs(id,project_id),
 ADD CONSTRAINT release_plans_service_rollback_identity UNIQUE(project_id,service_rollback_actor_id,service_rollback_key),
 ADD CONSTRAINT release_plans_service_rollback_complete CHECK(
 (service_rollback_run_id IS NULL AND service_rollback_actor_id IS NULL AND service_rollback_key IS NULL AND service_rollback_unit_version IS NULL)
 OR (service_rollback_run_id IS NOT NULL AND service_rollback_actor_id IS NOT NULL AND service_rollback_key IS NOT NULL AND service_rollback_unit_version IS NOT NULL AND service_rollback_unit_version>0)
 );
UPDATE instance_state SET schema_version=135;
