ALTER TABLE release_task_bindings ADD COLUMN review_id uuid REFERENCES release_plan_reviews(id);
UPDATE instance_state SET schema_version=157;
