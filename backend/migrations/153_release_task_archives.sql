CREATE TABLE release_task_archives (
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 run_id uuid NOT NULL,
 uploaded_by uuid NOT NULL REFERENCES users(id),
 archived_at timestamptz NOT NULL DEFAULT now(),
 receipt jsonb NOT NULL CHECK(jsonb_typeof(receipt)='object' AND octet_length(receipt::text)<=100000),
 sha256 text NOT NULL CHECK(sha256 ~ '^[0-9a-f]{64}$'),
 archive bytea NOT NULL CHECK(octet_length(archive) BETWEEN 1 AND 17825792),
 PRIMARY KEY(plan_id,run_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE CASCADE
);
CREATE INDEX release_task_archives_project ON release_task_archives(project_id,plan_id,archived_at DESC);
UPDATE instance_state SET schema_version=153;
