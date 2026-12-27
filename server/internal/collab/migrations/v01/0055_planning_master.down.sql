-- Reverse the v01 planning master tables in reverse dependency order.
-- The collab schema and its schema_version ledger are kept as metadata.
-- Policy subject_id can only be narrowed back to UUID when no role-key policy
-- rows exist. Preflight before any table DDL so valid role policies block the
-- downgrade while the planning tables and policy rows are still intact, with an
-- explicit recovery path instead of dropping data or rewriting policies.
-- The event trace_id column and per-source sequence constraint remain owned by
-- the event migrations (or by the event table itself on an isolated branch);
-- 0001_shared_foundation.down drops the whole collab.event table.
DO $$
DECLARE
    invalid_count BIGINT;
    role_count BIGINT;
    sample RECORD;
BEGIN
    SELECT count(*) INTO invalid_count
      FROM collab.policy
     WHERE subject_id !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$';
    IF invalid_count > 0 THEN
        SELECT count(*) INTO role_count
          FROM collab.policy
         WHERE subject_kind = 'role'
           AND subject_id !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$';
        SELECT id, subject_kind, subject_id INTO sample
          FROM collab.policy
         WHERE subject_id !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
         ORDER BY created_at ASC, id ASC
         LIMIT 1;
        RAISE EXCEPTION 'cannot downgrade 0055_planning_master: collab.policy has % row(s) with a non-UUID subject_id (% role subjects, e.g. policy % with subject_kind=% subject_id=%); back up collab.policy first, then either restore a pre-upgrade backup or explicitly export and remove those role policies before retrying; no tables have been dropped and no policy rows were modified or deleted',
            invalid_count, role_count, sample.id, sample.subject_kind, sample.subject_id
            USING ERRCODE = '23514';
    END IF;
END;
$$;

ALTER TABLE collab.policy
    DROP CONSTRAINT IF EXISTS policy_subject_id_format_check,
    DROP CONSTRAINT IF EXISTS policy_subject_kind_check;

DROP TABLE collab.release_content;
DROP TABLE collab.release;
DROP TABLE collab.iteration_requirement;
DROP TABLE collab.iteration;

ALTER TABLE collab.policy ALTER COLUMN subject_id TYPE UUID USING subject_id::uuid;
