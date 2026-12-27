-- Process events keep the originating trace id from the v0.1 envelope so
-- timeline queries and exports can return the complete envelope. Existing rows
-- keep an empty string; the trace client requires a non-empty value on writes.
ALTER TABLE collab.event ADD COLUMN trace_id TEXT NOT NULL DEFAULT '';
