-- What a torrent accumulated over its whole life on this installation. The
-- torrent engine only counts since the torrent was last opened, so every node
-- adds what it measured since its previous write (deltas, never absolute
-- values: two nodes may run the same torrent). One row per torrent some
-- download row refers to; a torrent never measured has no row, which readers
-- show as "unknown", not 0.
-- (ADDITIVE: older binaries neither read nor write it.) No FK: downloads has
-- one row per file and user, and the history outlives them.
CREATE TABLE IF NOT EXISTS torrent_totals (
    info_hash        TEXT        NOT NULL PRIMARY KEY CHECK (info_hash ~ '^[0-9a-f]{40}$'),
    downloaded       BIGINT      NOT NULL DEFAULT 0 CHECK (downloaded >= 0),
    uploaded         BIGINT      NOT NULL DEFAULT 0 CHECK (uploaded >= 0),
    active_seconds   BIGINT      NOT NULL DEFAULT 0 CHECK (active_seconds >= 0),
    seeding_seconds  BIGINT      NOT NULL DEFAULT 0 CHECK (seeding_seconds >= 0),
    last_activity_at TIMESTAMPTZ,
    seen_complete_at TIMESTAMPTZ,
    -- When counting began: a torrent older than this table has moved more.
    counted_since    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
