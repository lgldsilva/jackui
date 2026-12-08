DROP INDEX IF EXISTS idx_publication_intents_seed;
ALTER TABLE publication_intents
    DROP COLUMN IF EXISTS seed_error,
    DROP COLUMN IF EXISTS seed_download_id,
    DROP COLUMN IF EXISTS seed_requested;
ALTER TABLE publication_drive_destinations DROP COLUMN IF EXISTS seed_path;
ALTER TABLE downloads DROP COLUMN IF EXISTS keep_seeding;
