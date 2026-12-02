-- Operator-only per-task network override. Never inferred from target_gate=false.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS unrestricted_egress BOOLEAN NOT NULL DEFAULT FALSE;
