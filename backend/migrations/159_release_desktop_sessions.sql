CREATE TABLE release_desktop_challenges (
 id uuid PRIMARY KEY,
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 operator_id uuid NOT NULL REFERENCES users(id),
 review_id uuid REFERENCES release_plan_reviews(id),
 issued_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK (expires_at > issued_at),
 challenge jsonb NOT NULL,
 public_key bytea NOT NULL,
 observed_at timestamptz,
 state text CHECK (state IN ('running','not_running')),
 payload bytea,
 signature bytea,
 CHECK ((observed_at IS NULL AND state IS NULL AND payload IS NULL AND signature IS NULL)
     OR (observed_at IS NOT NULL AND state IS NOT NULL AND payload IS NOT NULL AND signature IS NOT NULL)),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE CASCADE,
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id) ON DELETE CASCADE
);
CREATE INDEX release_desktop_plan_issued ON release_desktop_challenges(plan_id,issued_at DESC,id);
UPDATE instance_state SET schema_version=159;
