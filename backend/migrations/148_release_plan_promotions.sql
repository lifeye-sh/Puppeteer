ALTER TABLE release_plans
 ADD COLUMN promotion_source_plan_id uuid,
 ADD COLUMN promotion_run_ids uuid[] NOT NULL DEFAULT '{}',
 ADD CONSTRAINT release_plans_promotion_source FOREIGN KEY (promotion_source_plan_id,project_id)
   REFERENCES release_plans(id,project_id) DEFERRABLE INITIALLY DEFERRED,
 ADD CONSTRAINT release_plans_promotion_evidence CHECK (
   (promotion_source_plan_id IS NULL AND cardinality(promotion_run_ids)=0)
   OR (promotion_source_plan_id IS NOT NULL AND promotion_source_plan_id<>id
       AND cardinality(promotion_run_ids) BETWEEN 1 AND 100 AND array_position(promotion_run_ids,NULL) IS NULL)
 );

CREATE UNIQUE INDEX release_plans_promotion_once
 ON release_plans(promotion_source_plan_id,unit_id,snapshot_sha256) WHERE promotion_source_plan_id IS NOT NULL;
UPDATE instance_state SET schema_version=148;
