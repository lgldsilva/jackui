-- The primary's word on the mounts an edge may serve by itself: who may see
-- them and the key its folder rules are stored under. The edge only reads it
-- (from its replica when the primary is down), so an audience edited on the
-- primary holds on every node.
-- (ADDITIVE: older binaries neither read nor write it.)
CREATE TABLE IF NOT EXISTS edge_libraries (
    name          TEXT PRIMARY KEY,
    library_id    TEXT NOT NULL CHECK (library_id <> ''),
    path          TEXT NOT NULL,
    allowed_users JSONB NOT NULL,
    restricted    BOOLEAN NOT NULL,
    user_subpath  BOOLEAN NOT NULL,
    mount_key     TEXT NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
