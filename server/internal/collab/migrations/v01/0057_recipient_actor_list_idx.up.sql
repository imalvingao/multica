-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY recipient_actor_list_idx
    ON collab.recipient (tenant_id, kind, id_ref, decision, handover_id);
