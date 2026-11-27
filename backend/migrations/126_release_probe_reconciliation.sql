-- Reconciliation releases only a read-only probe reservation. It never claims
-- remote success, changes the original outcome, or authorizes a retry.
ALTER TABLE release_probe_steps
 ADD COLUMN reconciled_at timestamptz,
 ADD COLUMN reconciled_by uuid,
 ADD COLUMN reconciliation_note text,
 ADD CONSTRAINT release_probe_reconciliation_complete CHECK (
   (reconciled_at IS NULL AND reconciled_by IS NULL AND reconciliation_note IS NULL)
   OR (reconciled_at IS NOT NULL AND reconciled_by IS NOT NULL
       AND reconciliation_note IS NOT NULL AND length(btrim(reconciliation_note)) BETWEEN 1 AND 1000
       AND state='unknown' AND deadline IS NOT NULL AND reconciled_at>=deadline
       AND request->>'operation' IS NOT NULL AND request->>'operation'='probe.host')
 );
DROP INDEX release_probe_active_asset;
CREATE UNIQUE INDEX release_probe_active_asset ON release_probe_steps(asset_id)
 WHERE state IN ('queued','running') OR (state='unknown' AND reconciled_at IS NULL);
ALTER TABLE release_probe_events DROP CONSTRAINT release_probe_events_from_state_check;
ALTER TABLE release_probe_events ADD CONSTRAINT release_probe_events_from_state_check
 CHECK(from_state IN ('','queued','running','unknown'));
ALTER TABLE release_probe_events DROP CONSTRAINT release_probe_events_reason_check;
ALTER TABLE release_probe_events ADD CONSTRAINT release_probe_events_reason_check
 CHECK(reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','dispatch_result_unknown','queue_expired','restored_requires_review','probe_failed','permission_denied','unsupported','reservation_released'));
ALTER TABLE release_probe_events ADD CONSTRAINT release_probe_reconciliation_event CHECK (
 (reason='reservation_released' AND from_state='unknown' AND to_state='unknown')
 OR (reason<>'reservation_released' AND from_state<>'unknown')
);
CREATE UNIQUE INDEX release_probe_reconciliation_once ON release_probe_events(run_id) WHERE reason='reservation_released';
UPDATE instance_state SET schema_version=126;
