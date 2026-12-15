-- Live upload progress of the publications each node runs right now, so the
-- Downloads page shows the bytes and speed of an upload whichever node the
-- user browses (an upload run by the ARM edge used to show no progress on the
-- primary). One row per running intent, rewritten every few seconds by the
-- node running it and removed when the upload ends; readers ignore stale rows
-- (ADDITIVE: older binaries neither read nor write it). No FK: a row only
-- lives while its upload runs and never outlives a cleanup of the intent.
CREATE TABLE IF NOT EXISTS publication_progress (
    intent_id  TEXT NOT NULL PRIMARY KEY CHECK (char_length(intent_id) BETWEEN 1 AND 200),
    node_id    TEXT NOT NULL CHECK (char_length(node_id) BETWEEN 1 AND 64),
    bytes      BIGINT NOT NULL CHECK (bytes >= 0),
    rate_bps   BIGINT NOT NULL DEFAULT 0 CHECK (rate_bps >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS publication_progress_node ON publication_progress (node_id);
