-- Explicit per-item shares. item_id is the container file identity or the
-- directory identity, never a path: the grant follows renames and moves inside
-- the mount and stops resolving when the item leaves the mount. Revocation is
-- recorded (revoked_at) rather than deleted, for audit; deleting a user removes
-- their rows through the cascade (the audit trail does not outlive the account).
CREATE TABLE IF NOT EXISTS atrest_shares (
    id                TEXT   PRIMARY KEY,
    scope_id          TEXT   NOT NULL REFERENCES atrest_scopes (id) ON DELETE CASCADE,
    owner_user_id     BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    item_kind         TEXT   NOT NULL CHECK (item_kind IN ('file', 'dir')),
    item_id           BYTEA  NOT NULL,
    mount_path        TEXT   NOT NULL,
    recipient_user_id BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    can_write         BOOLEAN NOT NULL DEFAULT TRUE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at        TIMESTAMPTZ,
    UNIQUE (scope_id, item_id, recipient_user_id)
);
CREATE INDEX IF NOT EXISTS atrest_shares_recipient
    ON atrest_shares (recipient_user_id) WHERE revoked_at IS NULL;
