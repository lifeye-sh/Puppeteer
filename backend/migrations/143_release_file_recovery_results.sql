-- Extend the existing file-run lifecycle to distinguish a verified application
-- recovery from an unknown remote outcome. Existing reservations remain intact.
DO $$
DECLARE item record;
BEGIN
 FOR item IN SELECT conname FROM pg_constraint
   WHERE conrelid='release_file_runs'::regclass AND contype='c'
     AND (SELECT attnum FROM pg_attribute WHERE attrelid=conrelid AND attname='state')=ANY(conkey)
 LOOP
  EXECUTE format('ALTER TABLE release_file_runs DROP CONSTRAINT %I',item.conname);
 END LOOP;
END $$;

ALTER TABLE release_file_runs DROP CONSTRAINT release_file_runs_reason_check;
ALTER TABLE release_file_runs
 ADD CONSTRAINT release_file_runs_state_check CHECK (state IN ('queued','running','succeeded','failed','cancelled','unknown')),
 ADD CONSTRAINT release_file_runs_reason_check CHECK (reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','queue_expired','dispatch_result_unknown','restored_requires_review','health_failed_removed','health_failed_rolled_back')),
 ADD CONSTRAINT release_file_runs_dispatch_check CHECK (
  (state IN ('queued','cancelled') AND request IS NULL AND request_sha256 IS NULL AND claim_token IS NULL AND started_at IS NULL AND deadline IS NULL)
  OR (state IN ('running','succeeded','failed','unknown') AND request IS NOT NULL AND request_sha256 IS NOT NULL AND request_sha256 ~ '^[0-9a-f]{64}$' AND claim_token IS NOT NULL AND started_at IS NOT NULL AND deadline>started_at AND deadline IS NOT NULL)),
 ADD CONSTRAINT release_file_runs_ended_check CHECK ((state IN ('queued','running'))=(ended_at IS NULL)),
 ADD CONSTRAINT release_file_runs_terminal_receipt_check CHECK ((state IN ('succeeded','failed'))=(receipt IS NOT NULL)),
 ADD CONSTRAINT release_file_runs_recovery_check CHECK ((state='failed')=(reason IN ('health_failed_removed','health_failed_rolled_back')));
ALTER TABLE release_file_events DROP CONSTRAINT release_file_events_to_state_check;
ALTER TABLE release_file_events DROP CONSTRAINT release_file_events_reason_check;
ALTER TABLE release_file_events
 ADD CONSTRAINT release_file_events_to_state_check CHECK (to_state IN ('queued','running','succeeded','failed','cancelled','unknown')),
 ADD CONSTRAINT release_file_events_reason_check CHECK (reason IN ('','cancelled_before_dispatch','cancel_requested_after_dispatch','queue_expired','dispatch_result_unknown','restored_requires_review','health_failed_removed','health_failed_rolled_back'));
UPDATE instance_state SET schema_version=143;
