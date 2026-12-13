-- Denormalize tenant_id onto usage_charges so every charge query can filter
-- by tenant without joining the usage table. On a database created by 0001
-- (which already has the column) the ADD COLUMN is a no-op; on an older
-- database the backfill populates it from the parent usage row.

ALTER TABLE usage_charges ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT '';

UPDATE usage_charges SET tenant_id = u.tenant_id
  FROM usage u
 WHERE usage_charges.usage_id = u.id
   AND usage_charges.tenant_id = '';

CREATE INDEX IF NOT EXISTS idx_usage_charges_tenant_budget ON usage_charges (tenant_id, budget_ref);
