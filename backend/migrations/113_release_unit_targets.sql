-- M19 owns associations only; M03 remains the owner of asset inventory.
ALTER TABLE release_units ADD CONSTRAINT release_units_id_project UNIQUE(id,project_id);
CREATE TABLE release_unit_targets (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 asset_kind text NOT NULL DEFAULT 'asset' CHECK(asset_kind='asset'),
 created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id) ON DELETE CASCADE,
 FOREIGN KEY(asset_id,asset_kind) REFERENCES resource_registry(id,kind),
 UNIQUE(unit_id,asset_id)
);
CREATE INDEX release_unit_targets_asset ON release_unit_targets(asset_id);
UPDATE instance_state SET schema_version=113;
