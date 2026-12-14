-- Reverting is only safe while the policy was never activated: a server that
-- ignores restrictions already in force would widen access. Refuse otherwise.
-- NOTE: this also drops the access audit trail; export it first if needed.
DO $$
BEGIN
    -- Nested: PL/pgSQL plans the whole condition, so an AND would still
    -- touch the table after an earlier down already dropped it.
    IF to_regclass('access_policy') IS NOT NULL THEN
        IF EXISTS (SELECT 1 FROM access_policy WHERE active) THEN
            RAISE EXCEPTION 'access policy is active: deactivate it before reverting 0037';
        END IF;
    END IF;
END $$;
ALTER TABLE auth_tokens DROP COLUMN IF EXISTS role;
DROP TABLE IF EXISTS access_audit;
DROP TABLE IF EXISTS user_permissions;
DROP TABLE IF EXISTS access_policy;
