ALTER TABLE release_projects ADD COLUMN artifact_keep_count integer NOT NULL DEFAULT 0
 CHECK (artifact_keep_count BETWEEN 0 AND 100);
UPDATE instance_state SET schema_version=139;
