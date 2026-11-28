CREATE TABLE release_plan_hooks (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 actor_id uuid NOT NULL REFERENCES users(id),
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
 unit_id uuid,
 source_plan_id uuid,
 secret_id uuid,
 secret_version bigint NOT NULL CHECK(secret_version>0),
 unit_version bigint NOT NULL CHECK(unit_version>0),
 component_version bigint NOT NULL CHECK(component_version>0),
 environment_version bigint NOT NULL CHECK(environment_version>0),
 target_sha256 text NOT NULL CHECK(target_sha256 ~ '^[0-9a-f]{64}$'),
 enabled boolean NOT NULL DEFAULT true,
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(id,project_id),
 CONSTRAINT release_plan_hooks_active_refs CHECK(NOT enabled OR (unit_id IS NOT NULL AND source_plan_id IS NOT NULL AND secret_id IS NOT NULL)),
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id) ON DELETE SET NULL (unit_id),
 FOREIGN KEY(source_plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE SET NULL (source_plan_id),
 FOREIGN KEY(secret_id,project_id,secret_version) REFERENCES release_project_secret_versions(secret_id,project_id,version) ON DELETE SET NULL (secret_id)
);
CREATE INDEX release_plan_hooks_project ON release_plan_hooks(project_id,enabled DESC,created_at DESC,id);
CREATE UNIQUE INDEX release_plan_hooks_enabled_name ON release_plan_hooks(project_id,lower(name)) WHERE enabled;

CREATE TABLE release_plan_hook_deliveries (
 hook_id uuid NOT NULL,
 project_id uuid NOT NULL,
 delivery_id uuid NOT NULL,
 plan_id uuid,
 body_sha256 text NOT NULL CHECK(body_sha256 ~ '^[0-9a-f]{64}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(hook_id,delivery_id),
 UNIQUE(plan_id),
 FOREIGN KEY(hook_id,project_id) REFERENCES release_plan_hooks(id,project_id),
 -- Keep the event consumed if the operator deletes the generated draft.
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE SET NULL (plan_id)
);
UPDATE instance_state SET schema_version=149;
