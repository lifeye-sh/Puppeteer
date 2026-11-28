-- A release version pins a set of component/platform artifacts. No mutable tags
-- or environment configuration are used to resolve its contents.
ALTER TABLE release_artifacts ADD CONSTRAINT release_artifacts_version_binding_key
 UNIQUE(id,project_id,component_id,target_os,target_arch,sha256);
CREATE TABLE release_versions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 name text NOT NULL CHECK(name ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'),
 description text NOT NULL DEFAULT '' CHECK(length(description)<=2000),
 manifest_sha256 text NOT NULL CHECK(manifest_sha256 ~ '^[0-9a-f]{64}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(id,project_id)
);
CREATE UNIQUE INDEX release_versions_project_name ON release_versions(project_id,lower(name));
CREATE INDEX release_versions_project ON release_versions(project_id,created_at DESC);
CREATE TABLE release_version_items (
 version_id uuid NOT NULL,
 project_id uuid NOT NULL,
 component_id uuid NOT NULL,
 target_os text NOT NULL,
 target_arch text NOT NULL,
 artifact_id uuid NOT NULL,
 sha256 text NOT NULL,
 PRIMARY KEY(version_id,component_id,target_os,target_arch),
 FOREIGN KEY(version_id,project_id) REFERENCES release_versions(id,project_id) ON DELETE CASCADE,
 FOREIGN KEY(artifact_id,project_id,component_id,target_os,target_arch,sha256)
  REFERENCES release_artifacts(id,project_id,component_id,target_os,target_arch,sha256)
);
CREATE INDEX release_version_items_artifact ON release_version_items(artifact_id);
UPDATE instance_state SET schema_version=120;
