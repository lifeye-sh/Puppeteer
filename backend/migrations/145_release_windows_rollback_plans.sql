ALTER TABLE release_windows_runs ADD CONSTRAINT release_windows_runs_project_key UNIQUE(id,project_id);
ALTER TABLE release_plans
 ADD COLUMN windows_rollback_run_id uuid,
 ADD COLUMN windows_rollback_revision bigint,
 ADD CONSTRAINT release_plans_windows_rollback_run FOREIGN KEY(windows_rollback_run_id,project_id) REFERENCES release_windows_runs(id,project_id),
 DROP CONSTRAINT release_plans_service_rollback_complete;
ALTER TABLE release_plans ADD CONSTRAINT release_plans_service_rollback_complete CHECK(
 (service_rollback_run_id IS NULL AND windows_rollback_run_id IS NULL AND windows_rollback_revision IS NULL AND
  service_rollback_actor_id IS NULL AND service_rollback_key IS NULL AND service_rollback_unit_version IS NULL)
 OR (num_nonnulls(service_rollback_run_id,windows_rollback_run_id)=1 AND service_rollback_actor_id IS NOT NULL
  AND service_rollback_key IS NOT NULL AND service_rollback_unit_version IS NOT NULL AND service_rollback_unit_version>0
  AND ((windows_rollback_run_id IS NULL AND windows_rollback_revision IS NULL)
       OR (windows_rollback_run_id IS NOT NULL AND windows_rollback_revision IS NOT NULL AND windows_rollback_revision>0)))
);
UPDATE instance_state SET schema_version=145;
