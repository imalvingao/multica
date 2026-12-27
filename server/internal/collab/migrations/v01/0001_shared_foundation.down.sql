-- Reverse v01 shared foundation in dependency order.
-- Only tables/objects introduced by this migration are removed; the collab schema
-- and its schema_version ledger are kept as migration metadata for the runner.

DROP TRIGGER IF EXISTS event_append_only ON collab.event;
DROP FUNCTION IF EXISTS collab.event_append_only();

DROP TABLE IF EXISTS collab.notice;
DROP TABLE IF EXISTS collab.relation;
DROP TABLE IF EXISTS collab.projection;
DROP TABLE IF EXISTS collab.inbox_event;
DROP TABLE IF EXISTS collab.outbox;
DROP TABLE IF EXISTS collab.event;
DROP TABLE IF EXISTS collab.import_map;
DROP TABLE IF EXISTS collab.request_key;
DROP TABLE IF EXISTS collab.policy;
