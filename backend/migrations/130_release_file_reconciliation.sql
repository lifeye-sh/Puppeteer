ALTER TABLE release_file_events DROP CONSTRAINT release_file_events_from_state_check;
ALTER TABLE release_file_events ADD CONSTRAINT release_file_events_from_state_check
 CHECK(from_state IN ('','queued','running','unknown'));
UPDATE instance_state SET schema_version=130;
CREATE INDEX release_file_runs_expiry_cursor ON release_file_runs(project_id,id)
 WHERE state IN ('queued','running');
