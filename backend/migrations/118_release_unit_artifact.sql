-- A unit pins one immutable artifact ID; platform/component consistency is also
-- enforced in the database, including during restore and future writers.
ALTER TABLE release_artifacts ADD CONSTRAINT release_artifacts_binding_key
 UNIQUE(id,project_id,component_id,target_os,target_arch);
ALTER TABLE release_units ADD COLUMN artifact_id uuid;
ALTER TABLE release_units ADD CONSTRAINT release_units_artifact_fk
 FOREIGN KEY(artifact_id,project_id,component_id,target_os,target_arch)
 REFERENCES release_artifacts(id,project_id,component_id,target_os,target_arch);
CREATE INDEX release_units_artifact ON release_units(artifact_id) WHERE artifact_id IS NOT NULL;
UPDATE instance_state SET schema_version=118;
