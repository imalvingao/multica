ALTER TABLE member DROP COLUMN IF EXISTS authz_version;
ALTER TABLE workspace DROP COLUMN IF EXISTS tenant_id;
DROP TABLE IF EXISTS tenant_membership;
DROP TABLE IF EXISTS tenant;
