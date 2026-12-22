-- What a torrent accumulated on this installation since it was downloaded. The
-- torrent engine only counts since the torrent was last opened, so every node
-- adds what it measured since its previous write (deltas, never absolute
-- values: two nodes may run the same torrent). One row per torrent some
-- download row refers to; a torrent never measured has no row, which readers
-- show as "unknown", not 0.
-- (ADDITIVE: older binaries neither read nor write it.) No FK, as downloads has
-- one row per file and user, but the totals do not outlive those rows: totals
-- that began before the oldest one are void and get deleted, so removing the
-- oldest download of a torrent starts them over even when others remain.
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
    -- The last writes that carried time of each kind: two nodes running the same
    -- torrent measure the same seconds.
    active_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    seeding_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
