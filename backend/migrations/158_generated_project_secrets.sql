ALTER TABLE release_project_secrets
 ADD COLUMN purpose text NOT NULL DEFAULT 'legacy'
 CHECK (purpose IN ('legacy','external','internal','webhook'));

-- Retain the request identity after deletion: a delayed retry must not recreate a key.
CREATE TABLE release_secret_generation_requests (
 project_id uuid NOT NULL REFERENCES release_projects(id) ON DELETE CASCADE,
 request_id uuid NOT NULL,
 secret_id uuid NOT NULL,
 version bigint NOT NULL CHECK (version BETWEEN 1 AND 100),
 PRIMARY KEY (project_id,request_id)
);
UPDATE instance_state SET schema_version=158;
