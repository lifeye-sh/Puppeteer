ALTER TABLE release_desktop_challenges ADD COLUMN claimed_at timestamptz, ADD COLUMN request_ip text NOT NULL DEFAULT '';
ALTER TABLE release_desktop_challenges DROP CONSTRAINT release_desktop_challenges_state_check;
ALTER TABLE release_desktop_challenges ADD CONSTRAINT release_desktop_challenges_state_check
 CHECK(state IN ('running','not_running','exited','failed','waiting_login'));
UPDATE instance_state SET schema_version=164;
