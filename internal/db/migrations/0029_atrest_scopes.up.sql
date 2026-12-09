-- One row per encrypted mount: its scope key sealed under the master key.
-- mount_name is the AAD, so a row cannot be reused under another mount name.
-- format_version records the container version the scope writes.
CREATE TABLE IF NOT EXISTS atrest_scopes (
    id             TEXT PRIMARY KEY,
    mount_name     TEXT NOT NULL UNIQUE,
    key_sealed     BYTEA NOT NULL,
    format_version INTEGER NOT NULL DEFAULT 1,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    rotated_at     TIMESTAMPTZ
);
