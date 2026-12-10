-- Scope-key rotation and the at-rest audit trail (US3, T038/T040).
--
-- key_sealed_next holds the NEW scope key (sealed under the master key, mount
-- name as AAD, like key_sealed) while a rotation job rewrites headers, markers,
-- indexes and entry names. The job needs both keys to resume after a crash;
-- completion swaps it into key_sealed and clears it in one statement.
ALTER TABLE atrest_scopes ADD COLUMN IF NOT EXISTS key_sealed_next BYTEA;

-- Append-only record of sharing, rotation and admin access to encrypted
-- content. It names mounts, item identities and user ids, never key material
-- and never plaintext paths (a share's path is in atrest_shares already, and
-- the audit row must stay meaningful after the item is renamed).
CREATE TABLE IF NOT EXISTS atrest_audit (
    id            BIGSERIAL PRIMARY KEY,
    at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    action        TEXT   NOT NULL,
    actor_user_id BIGINT REFERENCES users (id) ON DELETE SET NULL,
    mount_name    TEXT   NOT NULL DEFAULT '',
    subject_id    TEXT   NOT NULL DEFAULT '',
    target_user_id BIGINT REFERENCES users (id) ON DELETE SET NULL,
    detail        TEXT   NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS atrest_audit_at ON atrest_audit (at DESC);
CREATE INDEX IF NOT EXISTS atrest_audit_mount ON atrest_audit (mount_name, at DESC);
