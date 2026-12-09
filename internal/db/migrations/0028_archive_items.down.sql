-- Rolling back un-archives everything: archived downloads become active
-- again on the next worker tick / boot, archived publications reappear.
DROP TABLE IF EXISTS publication_intent_archives;
ALTER TABLE downloads DROP COLUMN IF EXISTS archived_at;
