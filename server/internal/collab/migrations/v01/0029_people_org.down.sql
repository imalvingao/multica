-- Reverse the v01 people organization tables in reverse dependency order.
-- The collab schema and its schema_version ledger are kept as metadata.

DROP TABLE collab.nomination;
DROP TABLE collab.binding;
DROP TABLE collab.org_member;
DROP TABLE collab.org;
