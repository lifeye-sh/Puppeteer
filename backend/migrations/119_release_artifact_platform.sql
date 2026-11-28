-- NULL means legacy/uninspected, never a successful platform check.
ALTER TABLE release_artifacts ADD COLUMN platform_report jsonb
 CHECK (platform_report IS NULL OR jsonb_typeof(platform_report)='object');
UPDATE instance_state SET schema_version=119;
