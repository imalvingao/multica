-- v01 split_01 origin lookup index from a created target object back to its origin.
CREATE INDEX CONCURRENTLY split_origin_target_idx
    ON collab.split_origin (tenant_id, scope_kind, scope_key, kind, target_id);
