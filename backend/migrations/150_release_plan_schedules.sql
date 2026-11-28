CREATE TABLE release_plan_schedules (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 actor_id uuid NOT NULL REFERENCES users(id),
 source_ip inet NOT NULL CHECK((family(source_ip)=4 AND masklen(source_ip)=32) OR (family(source_ip)=6 AND masklen(source_ip)=128)),
 idempotency_key uuid NOT NULL,
 request_sha256 text NOT NULL CHECK(request_sha256 ~ '^[0-9a-f]{64}$'),
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
 unit_id uuid,
 source_plan_id uuid,
 target_sha256 text NOT NULL CHECK(target_sha256 ~ '^[0-9a-f]{64}$'),
 scheduled_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK(expires_at=scheduled_at+interval '10 minutes'),
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','created','failed','missed','canceled')),
 reason text NOT NULL DEFAULT '',
 plan_id uuid,
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 created_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 UNIQUE(project_id,idempotency_key),
 UNIQUE(plan_id),
 CONSTRAINT release_plan_schedules_pending_refs CHECK(state<>'pending' OR (unit_id IS NOT NULL AND source_plan_id IS NOT NULL)),
 CHECK((state='pending')=(finished_at IS NULL)),
 CHECK(plan_id IS NULL OR state='created'),
 CHECK((state IN ('pending','created') AND reason='') OR (state='missed' AND reason='expired')
    OR (state='canceled' AND reason IN ('operator_canceled','restored'))
    OR (state='failed' AND reason IN ('permission_denied','configuration_changed','promotion_unverified','conflict','invalid'))),
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id) ON DELETE SET NULL (unit_id),
 FOREIGN KEY(source_plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE SET NULL (source_plan_id),
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id) ON DELETE SET NULL (plan_id)
);
CREATE INDEX release_plan_schedules_due ON release_plan_schedules(scheduled_at,id) WHERE state='pending';
CREATE UNIQUE INDEX release_plan_schedules_pending_source ON release_plan_schedules(project_id,source_plan_id,unit_id) WHERE state='pending';
CREATE INDEX release_plan_schedules_history ON release_plan_schedules(project_id,created_at DESC,id);
UPDATE instance_state SET schema_version=150;
