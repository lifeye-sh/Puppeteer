CREATE TABLE release_installer_definitions (
 digest text PRIMARY KEY CHECK(digest ~ '^[0-9a-f]{64}$'), project_id uuid NOT NULL, plan_id uuid NOT NULL, asset_id uuid NOT NULL,
 actor_id uuid NOT NULL REFERENCES users(id), review_id uuid REFERENCES release_plan_reviews(id),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(), expires_at timestamptz NOT NULL,
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE CASCADE,
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id) ON DELETE CASCADE
);
CREATE INDEX release_installer_definition_expiry ON release_installer_definitions(expires_at);
CREATE TABLE release_installer_observations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), definition_sha256 text NOT NULL REFERENCES release_installer_definitions(digest),
 product text NOT NULL, scope text NOT NULL CHECK(scope IN('machine','user')), action text NOT NULL CHECK(action IN('install','upgrade','repair','downgrade','uninstall')),
 journal jsonb NOT NULL CHECK(jsonb_typeof(journal)='object' AND octet_length(journal::text)<=4096),
 version bigint NOT NULL DEFAULT 1, imported_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(definition_sha256,product,scope,action)
);
CREATE INDEX release_installer_definition_plan ON release_installer_definitions(project_id,plan_id,asset_id);
UPDATE instance_state SET schema_version=156;
