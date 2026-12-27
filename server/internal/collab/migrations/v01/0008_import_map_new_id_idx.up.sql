-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY import_map_new_id_idx
    ON collab.import_map (tenant_id, new_id);
