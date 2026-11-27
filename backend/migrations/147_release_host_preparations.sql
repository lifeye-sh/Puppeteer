ALTER TABLE release_asset_reservations DROP CONSTRAINT release_asset_reservations_kind_check;
ALTER TABLE release_asset_reservations ADD CONSTRAINT release_asset_reservations_kind_check
 CHECK(kind IN ('files','systemd','systemd-operation','windows-service','windows-operation','file-operation','host-preparation'));

CREATE TABLE release_host_preparations (
 id uuid PRIMARY KEY,
 project_id uuid NOT NULL REFERENCES release_projects(id),
 plan_id uuid NOT NULL,
 asset_id uuid NOT NULL REFERENCES resource_registry(id),
 agent_id uuid NOT NULL REFERENCES agent_gateway_configs(id),
 asset_version bigint NOT NULL,
 binding_version bigint NOT NULL,
 project_version bigint NOT NULL,
 snapshot_sha256 char(64) NOT NULL,
 scope jsonb NOT NULL,
 digest char(64) NOT NULL,
 requester_id uuid NOT NULL REFERENCES users(id),
 reviewer_id uuid REFERENCES users(id),
 idempotency_key uuid NOT NULL,
 state text NOT NULL CHECK (state IN ('pending','approved','rejected','cancelled','running','waiting_restart','unknown','succeeded','failed')),
 version bigint NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL DEFAULT (now()+interval '24 hours'),
 deadline timestamptz,
 CHECK (requester_id IS DISTINCT FROM reviewer_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id),
 UNIQUE(project_id,requester_id,idempotency_key)
);
CREATE INDEX release_host_preparations_plan ON release_host_preparations(project_id,plan_id,created_at DESC,id);

CREATE FUNCTION release_reserve_host_preparation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.state IN ('running','unknown','waiting_restart') THEN
  INSERT INTO release_asset_reservations(asset_id,run_id,kind) VALUES(NEW.asset_id,NEW.id,'host-preparation')
  ON CONFLICT(asset_id) DO UPDATE SET run_id=EXCLUDED.run_id WHERE release_asset_reservations.run_id=EXCLUDED.run_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'asset already reserved' USING ERRCODE='23505'; END IF;
 ELSE
  DELETE FROM release_asset_reservations WHERE asset_id=NEW.asset_id AND run_id=NEW.id;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER release_host_preparation_reservation AFTER INSERT OR UPDATE OF state ON release_host_preparations FOR EACH ROW EXECUTE FUNCTION release_reserve_host_preparation();
UPDATE instance_state SET schema_version=147;
