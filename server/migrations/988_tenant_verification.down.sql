DROP TABLE IF EXISTS verification_throttle;
ALTER TABLE verification_code_lockout DROP COLUMN IF EXISTS purpose;
ALTER TABLE verification_code_lockout DROP COLUMN IF EXISTS target;
ALTER TABLE verification_code_lockout DROP COLUMN IF EXISTS channel;
ALTER TABLE verification_code DROP CONSTRAINT IF EXISTS verification_code_purpose_check;
ALTER TABLE verification_code ADD CONSTRAINT verification_code_purpose_check CHECK (purpose IN ('login','account_deletion'));
ALTER TABLE verification_code DROP COLUMN IF EXISTS target;
ALTER TABLE verification_code DROP COLUMN IF EXISTS channel;
