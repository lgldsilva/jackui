-- Matches a watchlist pass found beyond its cap of automatic downloads, kept
-- so later passes queue them (oldest first). `query` is the search that found
-- the row: one left behind by an older release, which edits a watchlist without
-- clearing this table, no longer matches and is ignored. Rows go away with
-- their hit, and so with the watchlist
-- (ADDITIVE: older binaries neither read nor write it).
CREATE TABLE IF NOT EXISTS watchlist_backlog (
    watchlist_id BIGINT NOT NULL,
    info_hash    TEXT NOT NULL,
    query        TEXT NOT NULL,
    tracker      TEXT NOT NULL DEFAULT '',
    found_at     TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (watchlist_id, info_hash),
    FOREIGN KEY (watchlist_id, info_hash) REFERENCES watchlist_seen (watchlist_id, info_hash) ON DELETE CASCADE
);
