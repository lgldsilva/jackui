-- Per-user at-rest identities (specs/001-encrypted-mounts/data-model.md).
-- public_key is an X25519 public key; private_sealed is the private key sealed
-- by JACKUI_ATREST_MASTER_KEY with the user id as additional data. Deleting the
-- user removes the row, which is intentional: their wraps become unusable with
-- it and the media stays readable by the remaining recipients.
CREATE TABLE IF NOT EXISTS atrest_users (
    user_id        BIGINT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    public_key     BYTEA NOT NULL,
    private_sealed BYTEA NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    rotated_at     TIMESTAMPTZ
);
