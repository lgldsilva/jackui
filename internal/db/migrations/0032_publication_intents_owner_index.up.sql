-- GET /api/publication/intents lists one owner's intents (up to 500, polled
-- every few seconds while one is in flight): read only that owner's rows
-- instead of scanning the whole table.
CREATE INDEX IF NOT EXISTS idx_publication_intents_owner_created
    ON publication_intents (owner_id, created_at DESC, id DESC);
