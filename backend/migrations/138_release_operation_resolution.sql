ALTER TABLE release_service_operations DROP CONSTRAINT release_service_operations_reason_check;
ALTER TABLE release_service_operations ADD CONSTRAINT release_service_operations_reason_check CHECK(reason IN ('','health_failed','cancelled_before_dispatch','cancel_requested_after_dispatch','queue_expired','dispatch_result_unknown','restored_requires_review','interrupted_verified','not_received_verified'));
UPDATE instance_state SET schema_version=138;
