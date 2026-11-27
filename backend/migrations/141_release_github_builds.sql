ALTER TABLE release_sources
 ADD COLUMN workflow_file text NOT NULL DEFAULT '',
 ADD COLUMN workflow_tag text NOT NULL DEFAULT '',
 ADD CONSTRAINT release_github_workflow_binding CHECK (
   (workflow_file='' AND workflow_tag='') OR
   (kind='github' AND secret_id IS NOT NULL
    AND workflow_file ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,90}\.ya?ml$'
    AND workflow_tag ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$')
 );
ALTER TABLE release_build_runs
 ADD COLUMN commit_sha text NOT NULL DEFAULT '',
 ADD COLUMN workflow_sha text NOT NULL DEFAULT '',
 ADD CONSTRAINT release_build_commits CHECK ((commit_sha='' AND workflow_sha='')
 OR (commit_sha ~ '^[0-9a-f]{40}$' AND workflow_sha ~ '^[0-9a-f]{40}$'));
ALTER TABLE release_build_runs DROP CONSTRAINT release_build_runs_state_check;
ALTER TABLE release_build_runs ADD CONSTRAINT release_build_runs_state_check
 CHECK (state IN ('submitting','queued','running','succeeded','failed','cancelled','unknown','rejected'));
ALTER TABLE release_build_runs ADD CHECK (state<>'rejected' OR (commit_sha<>'' AND queue_id=0 AND build_number=0));
UPDATE instance_state SET schema_version=141;
