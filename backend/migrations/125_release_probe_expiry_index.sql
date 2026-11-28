-- Bounded maintenance scans skip historical terminal/unknown records and use
-- stable keyset order. Unknown asset reservations remain in the existing index.
CREATE INDEX release_probe_expiry_scan ON release_probe_steps(project_id,run_id) WHERE state IN ('queued','running');
UPDATE instance_state SET schema_version=125;
