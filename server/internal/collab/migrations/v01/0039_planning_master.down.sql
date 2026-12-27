-- Reverse the v01 planning master tables in reverse dependency order.
-- The collab schema and its schema_version ledger are kept as metadata.

DROP TABLE collab.release_content;
DROP TABLE collab.release;
DROP TABLE collab.iteration_requirement;
DROP TABLE collab.iteration;

ALTER TABLE collab.policy ALTER COLUMN subject_id TYPE UUID USING subject_id::uuid;
