-- v01 stage gate remediation: record the actual human executor used for
-- separation of duties, add paused/superseded gate states for revoked checker
-- eligibility and upstream return invalidation, and retain the explicit
-- separation-of-duties override basis on votes. No foreign keys or cascades.
ALTER TABLE collab.gate ADD COLUMN actual_executor_user_id UUID;
ALTER TABLE collab.gate DROP CONSTRAINT gate_status_check;
ALTER TABLE collab.gate ADD CONSTRAINT gate_status_check CHECK (
    status IN ('pending', 'partially_passed', 'passed', 'returned', 'rejected', 'exempt', 'paused', 'superseded')
);
ALTER TABLE collab.vote ADD COLUMN sod_override_basis TEXT NOT NULL DEFAULT '';
