ALTER TABLE release_plans ADD CONSTRAINT release_plans_preflight_key UNIQUE(id,project_id,snapshot_sha256);
CREATE TABLE release_preflight_reports (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 plan_id uuid NOT NULL,
 project_id uuid NOT NULL,
 snapshot_sha256 text NOT NULL,
 project_version bigint NOT NULL CHECK(project_version>0),
 checked_by uuid NOT NULL,
 checked_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK(expires_at>checked_at),
 evidence jsonb NOT NULL CHECK(jsonb_typeof(evidence)='object' AND octet_length(evidence::text)<=262144),
 FOREIGN KEY(plan_id,project_id,snapshot_sha256) REFERENCES release_plans(id,project_id,snapshot_sha256) ON DELETE CASCADE
);
CREATE INDEX release_preflight_reports_plan ON release_preflight_reports(plan_id,checked_at DESC,id);
UPDATE instance_state SET schema_version=122;
