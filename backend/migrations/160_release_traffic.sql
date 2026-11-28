CREATE TABLE release_traffic_routes (
 id uuid PRIMARY KEY,
 project_id uuid NOT NULL REFERENCES release_projects(id),
 plan_id uuid NOT NULL,
 blue_asset_id uuid NOT NULL REFERENCES assets(id),
 green_asset_id uuid NOT NULL,
 binding_digest text NOT NULL,
 blue_artifact text NOT NULL CHECK(blue_artifact ~ '^[0-9a-f]{64}$'),
 green_artifact text NOT NULL CHECK(green_artifact ~ '^[0-9a-f]{64}$'),
 version bigint NOT NULL DEFAULT 1,
 requester_id uuid REFERENCES users(id),
 review_id uuid REFERENCES release_plan_reviews(id),
 request_ip text NOT NULL DEFAULT '',
 state text NOT NULL DEFAULT 'ready' CHECK (state IN ('ready','observing','live','rolled_back')),
 weight integer NOT NULL DEFAULT 0 CHECK(weight BETWEEN 0 AND 100),
 applied_version bigint NOT NULL DEFAULT 0,
 report jsonb NOT NULL DEFAULT '{}',
 instance_id uuid,
 sequence bigint NOT NULL DEFAULT 0,
 observed_at timestamptz,
 applied_at timestamptz,
 reason text NOT NULL DEFAULT '',
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id),
 FOREIGN KEY(plan_id,green_asset_id) REFERENCES release_plan_targets(plan_id,asset_id),
 CHECK(blue_asset_id<>green_asset_id)
);
CREATE INDEX release_traffic_plan ON release_traffic_routes(project_id,plan_id);
CREATE TABLE release_traffic_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 route_id uuid NOT NULL REFERENCES release_traffic_routes(id),
 actor_id uuid REFERENCES users(id),
 version bigint NOT NULL,
 action text NOT NULL,
 reason text NOT NULL,
 weight integer NOT NULL,
 evidence jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(route_id,version)
);
UPDATE instance_state SET schema_version=160;
