CREATE TABLE release_plan_service_grants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 actor_id uuid NOT NULL REFERENCES users(id),
 client_id uuid REFERENCES oauth_clients(id) ON DELETE SET NULL,
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
 unit_id uuid,
 source_plan_id uuid,
 unit_version bigint NOT NULL CHECK(unit_version>0),
 component_version bigint NOT NULL CHECK(component_version>0),
 environment_version bigint NOT NULL CHECK(environment_version>0),
 target_sha256 text NOT NULL CHECK(target_sha256 ~ '^[0-9a-f]{64}$'),
 enabled boolean NOT NULL DEFAULT true,
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(id,project_id),
 CONSTRAINT release_plan_service_grants_active_refs CHECK(NOT enabled OR (unit_id IS NOT NULL AND source_plan_id IS NOT NULL AND client_id IS NOT NULL)),
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id) ON DELETE SET NULL (unit_id),
 FOREIGN KEY(source_plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE SET NULL (source_plan_id)
);
CREATE INDEX release_plan_service_grants_project ON release_plan_service_grants(project_id,enabled DESC,created_at DESC,id);
CREATE UNIQUE INDEX release_plan_service_grants_binding ON release_plan_service_grants(project_id,client_id,source_plan_id,unit_id) WHERE enabled;
CREATE TABLE release_plan_service_deliveries (
 grant_id uuid NOT NULL,
 project_id uuid NOT NULL,
 delivery_id uuid NOT NULL,
 plan_id uuid,
 request_sha256 text NOT NULL CHECK(request_sha256 ~ '^[0-9a-f]{64}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(grant_id,delivery_id),
 UNIQUE(plan_id),
 FOREIGN KEY(grant_id,project_id) REFERENCES release_plan_service_grants(id,project_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE SET NULL (plan_id)
);
UPDATE instance_state SET schema_version=151;
