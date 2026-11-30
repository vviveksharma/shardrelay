ALTER TABLE documents ADD COLUMN IF NOT EXISTS namespace TEXT NOT NULL DEFAULT 'default';
ALTER TABLE documents ADD COLUMN IF NOT EXISTS error_message TEXT;

-- A PENDING row is created before the upload, so the checksum is computed later by the worker.
ALTER TABLE documents ALTER COLUMN checksum SET DEFAULT '';
