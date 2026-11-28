CREATE TABLE release_plan_reviews (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 plan_id uuid NOT NULL,
 snapshot_sha256 text NOT NULL CHECK(snapshot_sha256 ~ '^[0-9a-f]{64}$'),
 project_version bigint NOT NULL CHECK(project_version>0),
 requester_id uuid NOT NULL REFERENCES users(id),
 idempotency_key uuid NOT NULL,
 reason text NOT NULL CHECK(octet_length(reason) BETWEEN 1 AND 2000),
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','approved','rejected','cancelled')),
 reviewer_id uuid REFERENCES users(id),
 decision_note text NOT NULL DEFAULT '' CHECK(octet_length(decision_note)<=2000),
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL DEFAULT (now()+interval '24 hours'),
 decided_at timestamptz,
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id),
 UNIQUE(project_id,requester_id,idempotency_key),
 CHECK(expires_at>created_at),
 CHECK(reviewer_id IS NULL OR reviewer_id<>requester_id),
 CHECK((state='pending' AND reviewer_id IS NULL AND decided_at IS NULL AND decision_note='')
    OR (state='cancelled' AND reviewer_id IS NULL AND decided_at IS NOT NULL)
    OR (state IN ('approved','rejected') AND reviewer_id IS NOT NULL AND decided_at IS NOT NULL))
);
CREATE INDEX release_plan_reviews_plan ON release_plan_reviews(plan_id,created_at DESC);
UPDATE instance_state SET schema_version=128;
