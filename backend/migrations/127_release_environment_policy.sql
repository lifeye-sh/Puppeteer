ALTER TABLE release_environments ADD COLUMN access_policy jsonb;
ALTER TABLE release_environments ADD CONSTRAINT release_environment_policy_object CHECK (access_policy IS NULL OR jsonb_typeof(access_policy)='object');
UPDATE instance_state SET schema_version=127;
