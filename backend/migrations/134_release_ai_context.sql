ALTER TABLE ai_conversations DROP CONSTRAINT ai_conversations_context_type_check;
ALTER TABLE ai_conversations ADD CONSTRAINT ai_conversations_context_type_check
 CHECK(context_type IN ('','asset','session','project-unit'));
UPDATE instance_state SET schema_version=134;
