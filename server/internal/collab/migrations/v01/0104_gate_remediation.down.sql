-- Reverse of v01.0104_gate_remediation. Map new transient states back to
-- legacy states before restoring the original status constraint; paused maps to
-- returned rather than pending so rolled-back gates never collide with the
-- legacy active partial unique index.
UPDATE collab.gate SET status = 'returned' WHERE status = 'paused';
UPDATE collab.gate SET status = 'returned' WHERE status = 'superseded';
ALTER TABLE collab.vote DROP COLUMN IF EXISTS sod_override_basis;
ALTER TABLE collab.gate DROP CONSTRAINT IF EXISTS gate_status_check;
ALTER TABLE collab.gate ADD CONSTRAINT gate_status_check CHECK (
    status IN ('pending', 'partially_passed', 'passed', 'returned', 'rejected', 'exempt')
);
ALTER TABLE collab.gate DROP COLUMN IF EXISTS actual_executor_user_id;
