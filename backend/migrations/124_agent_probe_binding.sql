ALTER TABLE agent_gateway_configs ADD COLUMN probe_asset_id uuid REFERENCES assets(id);
ALTER TABLE agent_gateway_configs ADD COLUMN probe_asset_version bigint;
ALTER TABLE agent_gateway_configs ADD COLUMN probe_binding_version bigint NOT NULL DEFAULT 1 CHECK(probe_binding_version>0);
ALTER TABLE agent_gateway_configs ADD CONSTRAINT agent_probe_binding_pair CHECK((probe_asset_id IS NULL AND probe_asset_version IS NULL) OR (probe_asset_id IS NOT NULL AND probe_asset_version IS NOT NULL AND probe_asset_version>0));
CREATE UNIQUE INDEX agent_probe_asset ON agent_gateway_configs(probe_asset_id) WHERE probe_asset_id IS NOT NULL;
UPDATE instance_state SET schema_version=124;
