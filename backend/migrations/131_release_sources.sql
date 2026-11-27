CREATE TABLE release_sources (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL,
 component_id uuid NOT NULL,
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 kind text NOT NULL CHECK(kind IN ('github','jenkins')),
 endpoint text NOT NULL,
 repository text NOT NULL DEFAULT '',
 job text NOT NULL DEFAULT '',
 username text NOT NULL DEFAULT '',
 secret_id uuid,
 secret_version bigint,
 enabled boolean NOT NULL DEFAULT true,
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(id,project_id),
 UNIQUE(project_id,name),
 FOREIGN KEY(component_id,project_id) REFERENCES release_components(id,project_id),
 FOREIGN KEY(secret_id,project_id,secret_version) REFERENCES release_project_secret_versions(secret_id,project_id,version),
 CHECK((secret_id IS NULL AND secret_version IS NULL) OR (secret_id IS NOT NULL AND secret_version IS NOT NULL AND secret_version>0)),
 CHECK((kind='github' AND endpoint='https://api.github.com' AND repository<>'' AND job='' AND username='')
    OR (kind='jenkins' AND endpoint<>'' AND repository='' AND job<>'' AND username<>'' AND secret_id IS NOT NULL))
);
ALTER TABLE release_artifacts ADD CONSTRAINT release_artifacts_project_binding_key UNIQUE(id,project_id);
CREATE TABLE release_source_imports (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 source_id uuid NOT NULL,
 actor_id uuid NOT NULL REFERENCES users(id),
 idempotency_key uuid NOT NULL,
 request_sha256 text NOT NULL CHECK(request_sha256 ~ '^[0-9a-f]{64}$'),
 artifact_id uuid,
 selection jsonb NOT NULL CHECK(jsonb_typeof(selection)='object' AND octet_length(selection::text)<=4096),
 sha256 text NOT NULL CHECK(sha256 ~ '^[0-9a-f]{64}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,actor_id,idempotency_key),
 UNIQUE(artifact_id),
 FOREIGN KEY(source_id,project_id) REFERENCES release_sources(id,project_id),
 FOREIGN KEY(artifact_id,project_id) REFERENCES release_artifacts(id,project_id) ON DELETE SET NULL (artifact_id)
);
CREATE INDEX release_sources_project ON release_sources(project_id,created_at DESC,id);
CREATE INDEX release_source_imports_project ON release_source_imports(project_id,created_at DESC,id);
UPDATE instance_state SET schema_version=131;
