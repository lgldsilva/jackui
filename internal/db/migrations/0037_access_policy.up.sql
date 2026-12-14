-- Access policy (plan PLANO_JACKUI_ACESSO_E_UX, phase 3). ADDITIVE: older
-- binaries neither read nor write these tables. Nothing here changes what
-- anyone can do: the new matrix applies only after an admin activates it
-- explicitly (access_policy.active), bound to a reviewed preview digest.
--
-- access_policy: one row. version moves on EVERY policy change (activation,
-- exceptions) so each node drops cached decisions within its TTL.
CREATE TABLE IF NOT EXISTS access_policy (
    id           SMALLINT PRIMARY KEY CHECK (id = 1),
    active       BOOLEAN NOT NULL DEFAULT false,
    version      BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    digest       TEXT NOT NULL DEFAULT '' CHECK (digest ~ '^([0-9a-f]{64})?$'),
    activated_at TIMESTAMPTZ,
    activated_by BIGINT
);
INSERT INTO access_policy (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

-- Invites carry the profile the admin picked (user or guest; never admin).
-- Older binaries ignore the column and create a user: never roll back past
-- 0037 while guest invites are outstanding.
ALTER TABLE auth_tokens ADD COLUMN IF NOT EXISTS role TEXT NOT NULL DEFAULT 'user'
    CHECK (role IN ('user', 'guest'));

-- Per-account exceptions: a key absent inherits, true allows (within the
-- profile ceiling), false blocks. version guards against a stale editor.
CREATE TABLE IF NOT EXISTS user_permissions (
    user_id    BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    overrides  JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(overrides) = 'object'),
    version    BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by BIGINT
);

-- Audit: who did what to whom, with a safe reference only (ids, keys, codes;
-- never secrets, tokens or full private URLs). actor/subject are not foreign
-- keys on purpose: a deleted account must not erase its trail.
CREATE TABLE IF NOT EXISTS access_audit (
    id         BIGSERIAL PRIMARY KEY,
    at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_id   BIGINT,
    subject_id BIGINT,
    operation  TEXT NOT NULL CHECK (operation ~ '^[a-z_.]{1,64}$'),
    ref        TEXT NOT NULL DEFAULT '' CHECK (char_length(ref) <= 512),
    result     TEXT NOT NULL CHECK (result IN ('ok', 'denied', 'error')),
    reason     TEXT NOT NULL DEFAULT '' CHECK (char_length(reason) <= 500)
);
CREATE INDEX IF NOT EXISTS access_audit_at_idx ON access_audit (at DESC, id DESC);
CREATE INDEX IF NOT EXISTS access_audit_subject_idx ON access_audit (subject_id, at DESC);
