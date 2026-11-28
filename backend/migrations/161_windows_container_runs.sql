ALTER TABLE release_units DROP CONSTRAINT release_units_mode_check;
ALTER TABLE release_units ADD CONSTRAINT release_units_mode_check CHECK(mode IN ('files','systemd','windows-service','iis-static','iis-aspnet','iis-proxy','task','desktop','docker-compose','windows-container'));
ALTER TABLE release_asset_reservations DROP CONSTRAINT release_asset_reservations_kind_check;
ALTER TABLE release_asset_reservations ADD CONSTRAINT release_asset_reservations_kind_check CHECK(kind IN ('files','systemd','systemd-operation','windows-service','windows-operation','file-operation','host-preparation','windows-container'));

CREATE TABLE release_windows_container_runs (
 id uuid PRIMARY KEY,
 project_id uuid NOT NULL REFERENCES release_projects(id),
 plan_id uuid NOT NULL,
 unit_id uuid NOT NULL REFERENCES release_units(id),
 asset_id uuid NOT NULL REFERENCES resource_registry(id),
 agent_id uuid NOT NULL REFERENCES agent_gateway_configs(id),
 actor_id uuid NOT NULL REFERENCES users(id),
 action text NOT NULL CHECK(action IN ('check','deploy','rollback')),
 state text NOT NULL CHECK(state IN ('running','unknown','succeeded','failed')),
 request jsonb NOT NULL,
 receipt jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id)
);
CREATE INDEX release_windows_container_runs_unit ON release_windows_container_runs(unit_id,asset_id,created_at DESC);
CREATE TRIGGER release_windows_container_reservation AFTER INSERT OR UPDATE OF state ON release_windows_container_runs FOR EACH ROW EXECUTE FUNCTION release_reserve_asset('windows-container');
UPDATE instance_state SET schema_version=161;
