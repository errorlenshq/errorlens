-- Deleting an organization first closes it (deleted_at, no members, keys off), then a background job
-- removes its data in batches.
ALTER TABLE organizations ADD COLUMN deleted_at timestamptz;
