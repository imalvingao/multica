-- Restoring the old (tenant_id, stream, seq) uniqueness fails when different
-- sources share a stream sequence. Refuse the downgrade with an explicit
-- recovery condition instead of rewriting stored events. The migration runner
-- rolls back the whole step on error, leaving the current constraint in place.
DO $$
DECLARE
    collision RECORD;
BEGIN
    SELECT tenant_id, stream, seq, count(*) AS row_count
      INTO collision
      FROM collab.event
     GROUP BY tenant_id, stream, seq
    HAVING count(*) > 1
     LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION 'cannot restore event_stream_seq_unique: tenant %, stream %, seq % has % rows from different sources; back up collab.event and restore a pre-upgrade backup (or rebuild into a new schema) before downgrading; stored events are never renumbered',
            collision.tenant_id, collision.stream, collision.seq, collision.row_count
            USING ERRCODE = '23514';
    END IF;
END;
$$;

ALTER TABLE collab.event DROP CONSTRAINT event_source_stream_seq_unique;
ALTER TABLE collab.event
    ADD CONSTRAINT event_stream_seq_unique UNIQUE (tenant_id, stream, seq);
