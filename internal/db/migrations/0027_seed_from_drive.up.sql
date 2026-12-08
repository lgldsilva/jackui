-- Seed from Drive: after a direct (swarm) publication is verified on Drive,
-- the primary may keep seeding the torrent from the published copy, which is
-- mounted read-only on the primary (rclone).
--
-- downloads.keep_seeding pins a completed row's torrent in the streamer like
-- a seed-tracker torrent (never dropped by the idle GC, re-seeded at boot).
ALTER TABLE downloads
    ADD COLUMN IF NOT EXISTS keep_seeding BOOLEAN NOT NULL DEFAULT false;

-- seed_path is the directory, on the PRIMARY node, where this destination's
-- Drive folder is mounted; '' = the destination cannot be seeded from.
ALTER TABLE publication_drive_destinations
    ADD COLUMN IF NOT EXISTS seed_path TEXT NOT NULL DEFAULT ''
    CHECK (seed_path = '' OR (left(seed_path, 1) = '/' AND char_length(seed_path) <= 4096));

-- seed_requested: the owner asked to keep seeding from Drive; the primary's
-- reconciler links seed_download_id (the downloads row it seeds through) or
-- records why it cannot yet in seed_error.
ALTER TABLE publication_intents
    ADD COLUMN IF NOT EXISTS seed_requested BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS seed_download_id BIGINT NULL,
    ADD COLUMN IF NOT EXISTS seed_error TEXT NOT NULL DEFAULT ''
    CHECK (char_length(seed_error) <= 1024);

-- The reconciler scans only the intents that ask for (or still hold) a seed.
CREATE INDEX IF NOT EXISTS idx_publication_intents_seed ON publication_intents (created_at)
    WHERE seed_requested OR seed_download_id IS NOT NULL;
