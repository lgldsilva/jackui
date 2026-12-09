-- Who can open a mount's scope: one wrap of the scope key per allowed user.
-- A wrap is a nacl/box anonymous seal against the user's X25519 public key, so
-- granting access never needs the recipient's private key and never rewrites
-- media. Revoking here is the cryptographic step; removing the user from the
-- mount's allow-list already refuses requests immediately.
CREATE TABLE IF NOT EXISTS atrest_recipients (
    scope_id    TEXT   NOT NULL REFERENCES atrest_scopes (id) ON DELETE CASCADE,
    user_id     BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    wrapped_key BYTEA  NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (scope_id, user_id)
);
