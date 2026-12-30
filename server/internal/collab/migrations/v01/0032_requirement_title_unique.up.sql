-- single statement
CREATE UNIQUE INDEX CONCURRENTLY requirement_title_unique
    ON collab.requirement (tenant_id, scope_kind, scope_key, lower(btrim(title)))
    WHERE archived_at IS NULL;
