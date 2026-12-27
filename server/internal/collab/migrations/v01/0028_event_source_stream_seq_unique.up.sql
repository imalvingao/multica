-- Event sequence allocation is scoped per (tenant_id, source, stream): each
-- producer source maintains its own contiguous 1..N sequence and must never be
-- offset by another source writing to the same stream.
--
-- Existing rows allocated under the old per-stream key may contain per-source
-- gaps (for example a stream with demand seq 1, execution seq 2, demand seq 3).
-- Refuse the upgrade with an explicit recovery condition instead of rewriting
-- stored events. The migration runner rolls back the whole step on error,
-- leaving the old constraint and all rows untouched.
DO $$
DECLARE
    gap RECORD;
BEGIN
    SELECT tenant_id, source, stream, min(seq) AS min_seq,
           max(seq) AS max_seq, count(*) AS row_count
      INTO gap
      FROM collab.event
     GROUP BY tenant_id, source, stream
    HAVING min(seq) <> 1 OR max(seq) <> count(*)
     LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION 'cannot add per-source sequence uniqueness: tenant %, source %, stream % has min seq %, max seq %, % rows (per-source sequence gap); back up collab.event and restore a pre-upgrade backup before upgrading; stored events are never renumbered',
            gap.tenant_id, gap.source, gap.stream, gap.min_seq, gap.max_seq, gap.row_count
            USING ERRCODE = '23514';
    END IF;
END;
$$;

ALTER TABLE collab.event DROP CONSTRAINT event_stream_seq_unique;
ALTER TABLE collab.event
    ADD CONSTRAINT event_source_stream_seq_unique UNIQUE (tenant_id, source, stream, seq);
