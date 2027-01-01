-- v01 split_01 origin fingerprint lookup index from a source parent and baseline.
CREATE INDEX CONCURRENTLY split_origin_source_idx
    ON collab.split_origin (tenant_id, scope_kind, scope_key, parent_kind, parent_id, baseline_id);
