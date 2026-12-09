-- Archive: the owner may archive a download row or a Drive publication. An
-- archived item leaves the normal Downloads tabs and every torrent activity
-- for it stops (no download, no seed), but the row, its status, its seed
-- flags and its files stay, so unarchiving resumes it exactly as it was.
-- Additive and N-1 compatible: an older binary ignores both objects.
--
-- NULL = not archived.
ALTER TABLE downloads
    ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ NULL;

-- A publication's archive mark lives in its own table, not on
-- publication_intents: every UPDATE of an intent that still records a lease
-- runs the node fence (JKN01), so archiving a publication whose node died
-- holding it would fail. An insert/delete here never touches the intent row
-- (state, revision, lease and updated_at stay as they are).
CREATE TABLE IF NOT EXISTS publication_intent_archives (
    intent_id TEXT PRIMARY KEY REFERENCES publication_intents (id) ON DELETE CASCADE,
    archived_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
