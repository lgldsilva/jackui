-- Common-area rules and owner-issued private grants have separate writers
-- and lifetimes. Retain the version even when the last rule is removed.
CREATE TABLE IF NOT EXISTS resource_versions (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE CHECK (user_id > 0),
    mount TEXT NOT NULL CHECK (mount <> ''),
    version BIGINT NOT NULL CHECK (version > 0),
    PRIMARY KEY (user_id, mount)
);

CREATE TABLE IF NOT EXISTS resource_permissions (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id BIGINT NOT NULL DEFAULT 0 CHECK (owner_id = 0),
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE CHECK (user_id > 0),
    mount TEXT NOT NULL CHECK (mount <> ''),
    mount_key TEXT NOT NULL CHECK (mount_key ~ '^[0-9a-f]{64}$'),
    path TEXT NOT NULL,
    actions TEXT[] NOT NULL CHECK (cardinality(actions) > 0 AND actions <@
        ARRAY['list','play','export','upload','create','edit','rename','move','delete','share','drive']),
    deny BOOLEAN NOT NULL
);
CREATE INDEX IF NOT EXISTS resource_permissions_scope ON resource_permissions(user_id, mount);

CREATE TABLE IF NOT EXISTS shares (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE CHECK (owner_id > 0),
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE CHECK (user_id > 0 AND owner_id <> user_id),
    mount TEXT NOT NULL CHECK (mount <> ''),
    mount_key TEXT NOT NULL CHECK (mount_key ~ '^[0-9a-f]{64}$'),
    path TEXT NOT NULL CHECK (path <> ''), -- a share names a folder, never the whole personal root
    actions TEXT[] NOT NULL CHECK (actions = ARRAY['list'] OR actions = ARRAY['list','play']),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(owner_id, mount, path, user_id)
);
CREATE INDEX IF NOT EXISTS shares_incoming ON shares(user_id);

-- A later reactivation or rename must never resurrect an old private grant.
CREATE OR REPLACE FUNCTION revoke_inactive_shares() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status NOT IN ('active','') OR NEW.username <> OLD.username THEN
        WITH revoked AS (
            DELETE FROM shares WHERE owner_id = NEW.id OR user_id = NEW.id
            RETURNING id, user_id
        )
        INSERT INTO access_audit(subject_id, operation, ref, result, reason)
        SELECT user_id, 'shares.revoke', id::text, 'ok', 'account_changed' FROM revoked;
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER shares_account_change AFTER UPDATE OF status, username ON users
FOR EACH ROW EXECUTE FUNCTION revoke_inactive_shares();
