CREATE TABLE release_rollouts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 actor_id uuid NOT NULL REFERENCES users(id),
 request_key uuid NOT NULL,
 request_sha256 text NOT NULL,
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
 environment_id uuid NOT NULL REFERENCES release_environments(id),
 batch_size integer NOT NULL CHECK(batch_size BETWEEN 1 AND 64),
 failure_limit integer NOT NULL CHECK(failure_limit BETWEEN 0 AND 63),
 min_available integer NOT NULL CHECK(min_available BETWEEN 0 AND 255),
 traffic_mode text NOT NULL CHECK(traffic_mode IN ('downtime','external-drain')),
 dependencies jsonb NOT NULL,
 state text NOT NULL DEFAULT 'waiting' CHECK(state IN ('waiting','active','paused','succeeded','aborted')),
 reason text NOT NULL DEFAULT '',
 batch integer NOT NULL DEFAULT 1 CHECK(batch>0),
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 gate_until timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(id,project_id), UNIQUE(project_id,actor_id,request_key)
);
CREATE TABLE release_rollout_targets (
 rollout_id uuid NOT NULL,
 project_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 asset_id uuid NOT NULL,
 batch integer NOT NULL CHECK(batch>0),
 run_id uuid,
 reserved boolean NOT NULL DEFAULT true,
 PRIMARY KEY(rollout_id,unit_id,asset_id),
 FOREIGN KEY(rollout_id,project_id) REFERENCES release_rollouts(id,project_id) ON DELETE CASCADE,
 FOREIGN KEY(plan_id,project_id) REFERENCES release_plans(id,project_id),
 FOREIGN KEY(plan_id,asset_id) REFERENCES release_plan_targets(plan_id,asset_id),
 FOREIGN KEY(unit_id,project_id) REFERENCES release_units(id,project_id)
);
CREATE UNIQUE INDEX release_rollout_reservation ON release_rollout_targets(unit_id,asset_id) WHERE reserved;
CREATE UNIQUE INDEX release_rollout_current_run ON release_rollout_targets(run_id) WHERE run_id IS NOT NULL;
CREATE INDEX release_rollout_batches ON release_rollout_targets(rollout_id,batch);
CREATE TABLE release_rollout_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 rollout_id uuid NOT NULL REFERENCES release_rollouts(id) ON DELETE CASCADE,
 actor_id uuid REFERENCES users(id),
 action text NOT NULL,
 batch integer NOT NULL,
 details jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX release_rollout_event_history ON release_rollout_events(rollout_id,id DESC);

-- Unify only the fixed deployment receipts. Each success must still describe
-- the installed revision and runner from this specific frozen plan.
CREATE VIEW release_rollout_run_evidence AS
 WITH runs AS (
 SELECT r.id,r.project_id,r.unit_id,r.plan_id,r.asset_id,r.state,r.receipt,
 r.request->>'artifactSha256' AS artifact,i.runner_id,i.revision,i.quarantined FROM release_file_runs r JOIN release_file_instances i USING(project_id,unit_id,asset_id)
 UNION ALL
 SELECT r.id,r.project_id,r.unit_id,r.plan_id,r.asset_id,r.state,r.receipt,
 r.receipt->>'currentArtifactSha256',i.runner_id,i.revision,i.quarantined FROM release_service_runs r JOIN release_service_instances i USING(project_id,unit_id,asset_id)
 UNION ALL
 SELECT r.id,r.project_id,r.unit_id,r.plan_id,r.asset_id,r.state,r.receipt,
 r.receipt->'current'->>'artifactSha256',i.runner_id,i.revision,i.quarantined FROM release_windows_runs r JOIN release_service_instances i USING(project_id,unit_id,asset_id))
 SELECT r.id,r.project_id,r.unit_id,r.plan_id,r.asset_id,r.state,
 COALESCE(r.state='succeeded' AND r.receipt->>'state'='succeeded'
 AND r.receipt->>'revision'=r.revision::text AND r.receipt->'binding'->>'runnerId'=r.runner_id::text
 AND r.receipt->'binding'->>'planSha256'=p.snapshot_sha256 AND r.artifact=p.snapshot->'artifact'->>'sha256'
 AND NOT r.quarantined,false) AS installed,a.run_id AS reservation
 FROM runs r JOIN release_plans p ON (p.project_id,p.id)=(r.project_id,r.plan_id)
 LEFT JOIN release_asset_reservations a ON a.asset_id=r.asset_id;

-- A terminal failure closes admission in the same transaction that records
-- the runner result. Already admitted targets may finish while paused.
CREATE FUNCTION release_rollout_observe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE target release_rollout_targets%ROWTYPE; campaign release_rollouts%ROWTYPE; failures integer;
BEGIN
 IF NEW.state=OLD.state OR NEW.state NOT IN ('failed','cancelled','unknown') THEN RETURN NEW; END IF;
 SELECT * INTO target FROM release_rollout_targets WHERE run_id=NEW.id AND reserved;
 IF NOT FOUND THEN RETURN NEW; END IF;
 SELECT * INTO campaign FROM release_rollouts WHERE id=target.rollout_id FOR UPDATE;
 SELECT count(*) INTO failures FROM release_rollout_targets t JOIN release_rollout_run_evidence e ON e.id=t.run_id
 WHERE t.rollout_id=campaign.id AND t.batch=campaign.batch AND e.state IN ('failed','cancelled','unknown');
 IF campaign.state='active' AND (NEW.state='unknown' OR failures>campaign.failure_limit) THEN
 UPDATE release_rollouts SET state='paused',reason=CASE WHEN NEW.state='unknown' THEN 'unknown' ELSE 'failure_limit' END,
 version=version+1,gate_until=NULL WHERE id=campaign.id;
 INSERT INTO release_rollout_events(rollout_id,action,batch,details) VALUES(campaign.id,'automatic_pause',campaign.batch,jsonb_build_object('state',NEW.state,'runId',NEW.id));
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER rollout_file_result AFTER UPDATE OF state ON release_file_runs FOR EACH ROW EXECUTE FUNCTION release_rollout_observe();
CREATE TRIGGER rollout_service_result AFTER UPDATE OF state ON release_service_runs FOR EACH ROW EXECUTE FUNCTION release_rollout_observe();
CREATE TRIGGER rollout_windows_result AFTER UPDATE OF state ON release_windows_runs FOR EACH ROW EXECUTE FUNCTION release_rollout_observe();
UPDATE instance_state SET schema_version=152;
