ALTER TABLE release_versions ADD CONSTRAINT release_versions_plan_key UNIQUE(id,project_id,manifest_sha256);
CREATE TABLE release_plans (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 unit_id uuid NOT NULL,
 component_id uuid NOT NULL,
 environment_id uuid NOT NULL,
 release_version_id uuid NOT NULL,
 manifest_sha256 text NOT NULL,
 name text NOT NULL CHECK(name ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'),
 status text NOT NULL DEFAULT 'draft' CHECK(status='draft'),
 snapshot jsonb NOT NULL CHECK(jsonb_typeof(snapshot)='object' AND octet_length(snapshot::text)<=1048576),
 snapshot_sha256 text NOT NULL CHECK(snapshot_sha256 ~ '^[0-9a-f]{64}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(id,project_id),
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id),
 FOREIGN KEY(component_id,project_id) REFERENCES release_components(id,project_id),
 FOREIGN KEY(environment_id,project_id) REFERENCES release_environments(id,project_id),
 FOREIGN KEY(release_version_id,project_id,manifest_sha256) REFERENCES release_versions(id,project_id,manifest_sha256)
);
CREATE UNIQUE INDEX release_plans_name ON release_plans(project_id,lower(name));
CREATE INDEX release_plans_version ON release_plans(release_version_id);
CREATE INDEX release_plans_unit ON release_plans(unit_id);
CREATE TABLE release_plan_targets (
 plan_id uuid NOT NULL,
 project_id uuid NOT NULL,
 asset_id uuid NOT NULL REFERENCES assets(id),
 PRIMARY KEY(plan_id,asset_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE CASCADE
);
CREATE INDEX release_plan_targets_asset ON release_plan_targets(asset_id);
CREATE TABLE release_plan_secret_refs (
 plan_id uuid NOT NULL,
 project_id uuid NOT NULL,
 secret_id uuid NOT NULL,
 secret_version bigint NOT NULL,
 PRIMARY KEY(plan_id,secret_id,secret_version),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE CASCADE,
 FOREIGN KEY(secret_id,project_id,secret_version) REFERENCES release_project_secret_versions(secret_id,project_id,version)
);
CREATE INDEX release_plan_secret_refs_secret ON release_plan_secret_refs(secret_id,project_id,secret_version);
UPDATE instance_state SET schema_version=121;
