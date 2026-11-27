-- M19 owns release_units; runtime definitions do not execute host operations.
ALTER TABLE release_units ADD COLUMN runtime_config jsonb
 CHECK (runtime_config IS NULL OR (jsonb_typeof(runtime_config)='object' AND octet_length(runtime_config::text)<=524288));
UPDATE instance_state SET schema_version=116;
