-- Reverse v01 shared foundation in dependency order.
-- Only objects introduced by the recorded migration are removed; the collab schema
-- and its schema_version ledger are kept as migration metadata for the runner.

DROP TRIGGER outbox_event_reference_check ON collab.outbox;
DROP TRIGGER inbox_event_event_reference_check ON collab.inbox_event;
DROP TRIGGER notice_event_reference_check ON collab.notice;
DROP TRIGGER event_append_only ON collab.event;

DROP FUNCTION collab.validate_event_reference();
DROP FUNCTION collab.event_append_only();

DROP TABLE collab.notice;
DROP TABLE collab.relation;
DROP TABLE collab.projection;
DROP TABLE collab.inbox_event;
DROP TABLE collab.outbox;
DROP TABLE collab.event;
DROP TABLE collab.import_map;
DROP TABLE collab.request_key;
DROP TABLE collab.policy;
