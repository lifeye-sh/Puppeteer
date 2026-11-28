-- M19 immutable uploaded ZIP versions; bytes follow the existing PostgreSQL chunk model.
CREATE TABLE release_artifacts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL,
 component_id uuid NOT NULL,
 version text NOT NULL CHECK (version ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'),
 target_os text NOT NULL CHECK (target_os IN ('linux','windows')),
 target_arch text NOT NULL CHECK (target_arch IN ('amd64','arm64')),
 filename text NOT NULL,
 sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
 size bigint NOT NULL CHECK (size BETWEEN 1 AND 33554432),
 expanded_size bigint NOT NULL CHECK (expanded_size BETWEEN 0 AND 134217728),
 entry_count integer NOT NULL CHECK (entry_count BETWEEN 1 AND 2000),
 created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(component_id,project_id) REFERENCES release_components(id,project_id),
 UNIQUE(project_id,component_id,version,target_os,target_arch)
);
CREATE INDEX release_artifacts_project ON release_artifacts(project_id,created_at DESC,id);
CREATE TABLE release_artifact_chunks (
 artifact_id uuid NOT NULL REFERENCES release_artifacts(id) ON DELETE CASCADE,
 chunk_index integer NOT NULL CHECK (chunk_index BETWEEN 0 AND 31),
 payload bytea NOT NULL CHECK (octet_length(payload) BETWEEN 1 AND 1048576),
 PRIMARY KEY(artifact_id,chunk_index)
);
UPDATE instance_state SET schema_version=117;
