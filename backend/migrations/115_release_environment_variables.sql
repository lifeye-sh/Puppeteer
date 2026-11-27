-- M19: project-local encrypted secrets and pinned environment references.
CREATE TABLE release_project_secrets (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 name text NOT NULL CHECK (name ~ '^[A-Z_][A-Z0-9_]{0,127}$'),
 version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,name), UNIQUE(id,project_id)
);
CREATE TABLE release_project_secret_versions (
 secret_id uuid NOT NULL,
 project_id uuid NOT NULL,
 version bigint NOT NULL CHECK (version > 0),
 sealed bytea NOT NULL CHECK (octet_length(sealed) BETWEEN 29 AND 16412),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(secret_id,project_id,version),
 FOREIGN KEY(secret_id,project_id) REFERENCES release_project_secrets(id,project_id) ON DELETE CASCADE
);
CREATE TABLE release_environment_variables (
 project_id uuid NOT NULL,
 environment_id uuid NOT NULL,
 name text NOT NULL CHECK (name ~ '^[A-Z_][A-Z0-9_]{0,127}$'),
 value text,
 secret_id uuid,
 secret_version bigint,
 PRIMARY KEY(environment_id,name),
 CHECK ((value IS NOT NULL AND secret_id IS NULL AND secret_version IS NULL AND octet_length(value)<=4096)
     OR (value IS NULL AND secret_id IS NOT NULL AND secret_version IS NOT NULL)),
 FOREIGN KEY(environment_id,project_id) REFERENCES release_environments(id,project_id) ON DELETE CASCADE,
 FOREIGN KEY(secret_id,project_id,secret_version) REFERENCES release_project_secret_versions(secret_id,project_id,version)
);
CREATE INDEX release_environment_variables_secret ON release_environment_variables(secret_id,project_id,secret_version);
UPDATE instance_state SET schema_version=115;
