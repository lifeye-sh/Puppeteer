ALTER TABLE notification_events
 ADD COLUMN project_file_run_id uuid REFERENCES release_file_runs(id),
 ADD COLUMN project_service_run_id uuid REFERENCES release_service_runs(id),
 ADD CONSTRAINT notification_events_project_run CHECK (
   (project_file_run_id IS NULL AND project_service_run_id IS NULL AND event_type NOT LIKE 'project.release.%')
   OR (num_nonnulls(project_file_run_id,project_service_run_id)=1
       AND request_id IS NULL AND database_order_id IS NULL AND system_event_id IS NULL
       AND event_type IN ('project.release.succeeded','project.release.failed','project.release.unknown','project.release.cancelled'))
 );
CREATE INDEX notification_events_project_files ON notification_events(project_file_run_id) WHERE project_file_run_id IS NOT NULL;
CREATE INDEX notification_events_project_services ON notification_events(project_service_run_id) WHERE project_service_run_id IS NOT NULL;
UPDATE instance_state SET schema_version=136;
