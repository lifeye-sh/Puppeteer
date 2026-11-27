ALTER TABLE release_file_runs ADD CONSTRAINT release_file_runs_project_key UNIQUE(id,project_id);
ALTER TABLE release_plans
 ADD COLUMN rollback_run_id uuid,
 ADD COLUMN rollback_actor_id uuid REFERENCES users(id),
 ADD COLUMN rollback_key uuid,
 ADD COLUMN rollback_unit_version bigint,
 ADD CONSTRAINT release_plans_rollback_run FOREIGN KEY(rollback_run_id,project_id) REFERENCES release_file_runs(id,project_id),
 ADD CONSTRAINT release_plans_rollback_identity UNIQUE(project_id,rollback_actor_id,rollback_key),
 ADD CONSTRAINT release_plans_rollback_complete CHECK(
 (rollback_run_id IS NULL AND rollback_actor_id IS NULL AND rollback_key IS NULL AND rollback_unit_version IS NULL)
 OR (rollback_run_id IS NOT NULL AND rollback_actor_id IS NOT NULL AND rollback_key IS NOT NULL AND rollback_unit_version IS NOT NULL AND rollback_unit_version>0)
 );
UPDATE instance_state SET schema_version=133;
