DO $$
BEGIN
    IF to_regclass('access_policy') IS NOT NULL THEN
        IF EXISTS (SELECT 1 FROM access_policy WHERE active) THEN
            RAISE EXCEPTION 'deactivate access policy before reverting 0038';
        END IF;
    END IF;
END $$;
DROP TRIGGER IF EXISTS shares_account_change ON users;
DROP FUNCTION IF EXISTS revoke_inactive_shares();
DROP TABLE IF EXISTS shares;
DROP TABLE IF EXISTS resource_permissions;
DROP TABLE IF EXISTS resource_versions;
