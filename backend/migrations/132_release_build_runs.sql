CREATE TABLE release_build_runs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 source_id uuid NOT NULL,
 source_version bigint NOT NULL CHECK(source_version>0),
 actor_id uuid NOT NULL REFERENCES users(id),
 idempotency_key uuid NOT NULL,
 state text NOT NULL DEFAULT 'submitting' CHECK(state IN ('submitting','queued','running','succeeded','failed','cancelled','unknown')),
 queue_id bigint NOT NULL DEFAULT 0 CHECK(queue_id>=0),
 build_number bigint NOT NULL DEFAULT 0 CHECK(build_number>=0),
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 cancel_attempts integer NOT NULL DEFAULT 0 CHECK(cancel_attempts BETWEEN 0 AND 10),
 cancel_at timestamptz,
 quarantined boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,actor_id,idempotency_key),
 FOREIGN KEY(source_id,project_id) REFERENCES release_sources(id,project_id),
 CHECK(build_number=0 OR queue_id>0),
 CHECK(state NOT IN ('running','succeeded','failed') OR build_number>0),
 CHECK(state NOT IN ('queued','cancelled') OR queue_id>0),
 CHECK((cancel_attempts=0 AND cancel_at IS NULL) OR (cancel_attempts>0 AND cancel_at IS NOT NULL))
);
CREATE UNIQUE INDEX release_build_active_source ON release_build_runs(source_id) WHERE state IN ('submitting','queued','running','unknown');
CREATE INDEX release_build_history ON release_build_runs(project_id,source_id,created_at DESC,id DESC);
CREATE INDEX release_build_pending ON release_build_runs(project_id,id) WHERE state IN ('submitting','queued','running','unknown') AND NOT quarantined;
UPDATE instance_state SET schema_version=132;
