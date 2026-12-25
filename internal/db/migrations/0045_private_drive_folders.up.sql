-- Private Drive destinations: what a user publishes to a per_user destination
-- goes into a folder named after them, and nobody else (but an administrator)
-- reads it. ADDITIVE: every existing destination keeps per_user = false, which
-- changes nothing. Older binaries never write the new column; the trigger on
-- publication_intents refuses what they would publish outside the folder.
--
-- SQLSTATE JKP01: the publication is outside its owner's private folder, or
-- the owner's name cannot be reserved. JKP02: the destination cannot be (or
-- stop being) private as asked.
ALTER TABLE publication_drive_destinations
    ADD COLUMN IF NOT EXISTS per_user BOOLEAN NOT NULL DEFAULT false;
-- Without a seed_path nobody would know which folder of a mount is private.
ALTER TABLE publication_drive_destinations
    ADD CONSTRAINT publication_drive_destinations_private_path CHECK (NOT per_user OR char_length(seed_path) > 0);

-- The folder name each account holds in the private destinations: always its
-- username. No foreign key on purpose: the name of a deleted account stays
-- taken, so a new account with the same name never inherits its files. To free
-- it, empty the folder on Drive and delete the row.
CREATE TABLE IF NOT EXISTS publication_user_folders (
    folder     TEXT PRIMARY KEY CHECK (folder <> ''),
    fold_key   TEXT NOT NULL UNIQUE,
    user_id    BIGINT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Every folder that has been the mount of a private destination. Never emptied
-- by the application: deleting the destination must not open its files.
CREATE TABLE IF NOT EXISTS publication_private_roots (
    path       TEXT NOT NULL CHECK (left(path, 1) = '/'),
    folder_id  TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (path, folder_id)
);

-- Names rclone may take for the same folder: it matches Unicode forms, and
-- letter case on some setups.
CREATE FUNCTION publication_folder_key(name TEXT) RETURNS TEXT
LANGUAGE sql IMMUTABLE AS $$ SELECT lower(normalize(name, NFC)) $$;

-- path is dir or below it.
CREATE FUNCTION publication_path_within(dir TEXT, path TEXT) RETURNS BOOLEAN
LANGUAGE sql IMMUTABLE AS $$ SELECT starts_with(path || '/', dir || '/') $$;

CREATE FUNCTION publication_destination_privacy() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    refused CONSTANT TEXT := 'JKP02';
BEGIN
    IF (TG_OP = 'UPDATE' AND NEW.per_user <> OLD.per_user) OR (TG_OP = 'INSERT' AND NEW.per_user) THEN
        -- Runs with the row locked against the FOR SHARE of
        -- publication_intents_private_folder: no publication slips in between.
        IF EXISTS (SELECT 1 FROM publication_intents
                   WHERE target_account_id = NEW.account_id AND destination_id = NEW.logical_id)
           OR EXISTS (SELECT 1 FROM publication_drive_uploads
                      WHERE account_id = NEW.account_id AND destination_id = NEW.logical_id) THEN
            RAISE EXCEPTION 'destination already has publications' USING ERRCODE = refused;
        END IF;
    END IF;
    IF NEW.per_user THEN
        -- An empty path is left to the CHECK constraints.
        IF NEW.seed_path <> '' AND EXISTS (SELECT 1 FROM publication_drive_destinations d
                   WHERE (d.account_id, d.logical_id) <> (NEW.account_id, NEW.logical_id) AND d.seed_path <> ''
                     AND publication_path_within(NEW.seed_path, d.seed_path)) THEN
            RAISE EXCEPTION 'another destination is mounted inside this path' USING ERRCODE = refused;
        END IF;
        IF EXISTS (SELECT 1 FROM publication_drive_destinations d
                   WHERE (d.account_id, d.logical_id) <> (NEW.account_id, NEW.logical_id)
                     AND d.folder_id = NEW.folder_id AND NOT d.per_user) THEN
            RAISE EXCEPTION 'a common destination uses the same Drive folder' USING ERRCODE = refused;
        END IF;
        IF NEW.seed_path <> '' AND EXISTS (SELECT 1 FROM publication_private_roots r WHERE r.path <> NEW.seed_path
                   AND (publication_path_within(r.path, NEW.seed_path) OR publication_path_within(NEW.seed_path, r.path))) THEN
            RAISE EXCEPTION 'a private folder cannot hold another' USING ERRCODE = refused;
        END IF;
        INSERT INTO publication_private_roots (path, folder_id) VALUES (NEW.seed_path, NEW.folder_id)
        ON CONFLICT DO NOTHING;
    ELSIF EXISTS (SELECT 1 FROM publication_private_roots r
                  WHERE r.folder_id = NEW.folder_id
                     OR (NEW.seed_path <> '' AND publication_path_within(r.path, NEW.seed_path))) THEN
        RAISE EXCEPTION 'this folder is private' USING ERRCODE = refused;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER trg_publication_destination_privacy
    BEFORE INSERT OR UPDATE OF account_id, logical_id, folder_id, seed_path, per_user ON publication_drive_destinations
    FOR EACH ROW EXECUTE FUNCTION publication_destination_privacy();

-- Serializes "this name becomes a folder" with "an account takes this name".
CREATE FUNCTION publication_folder_lock() RETURNS void
LANGUAGE sql AS $$ SELECT pg_advisory_xact_lock(hashtextextended('jackui.publication_user_folders', 0)) $$;

CREATE FUNCTION publication_reserve_folder(uid BIGINT, name TEXT) RETURNS BOOLEAN
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM publication_user_folders WHERE user_id = uid AND folder = name) THEN
        RETURN true;
    END IF;
    PERFORM publication_folder_lock();
    IF EXISTS (SELECT 1 FROM users WHERE id <> uid AND publication_folder_key(username) = publication_folder_key(name)) THEN
        RETURN false;
    END IF;
    INSERT INTO publication_user_folders (folder, fold_key, user_id)
    VALUES (name, publication_folder_key(name), uid) ON CONFLICT DO NOTHING;
    RETURN EXISTS (SELECT 1 FROM publication_user_folders WHERE user_id = uid AND folder = name);
END;
$$;

CREATE FUNCTION publication_intents_private_folder() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    private BOOLEAN;
    owner_name TEXT;
BEGIN
    SELECT per_user INTO private FROM publication_drive_destinations
    WHERE account_id = NEW.target_account_id AND logical_id = NEW.destination_id FOR SHARE;
    IF private IS NOT TRUE THEN
        RETURN NEW;
    END IF;
    SELECT username INTO owner_name FROM users WHERE id = NEW.owner_id;
    IF COALESCE(owner_name, '') = '' OR split_part(NEW.remote_dir, '/', 1) <> owner_name THEN
        RAISE EXCEPTION 'publication outside its owner''s private folder' USING ERRCODE = 'JKP01';
    END IF;
    IF NOT publication_reserve_folder(NEW.owner_id, owner_name) THEN
        RAISE EXCEPTION 'private folder name belongs to another account' USING ERRCODE = 'JKP01';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER trg_publication_intents_private_folder
    BEFORE INSERT OR UPDATE OF owner_id, target_account_id, destination_id, remote_dir ON publication_intents
    FOR EACH ROW EXECUTE FUNCTION publication_intents_private_folder();

-- A reserved name goes to no other account, and its holder keeps it: seeding
-- and the folder listing follow the username.
CREATE FUNCTION users_private_folder_name() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.username = OLD.username THEN
        RETURN NEW;
    END IF;
    PERFORM publication_folder_lock();
    IF EXISTS (SELECT 1 FROM publication_user_folders
               WHERE (user_id <> NEW.id AND fold_key = publication_folder_key(NEW.username))
                  OR (user_id = NEW.id AND folder <> NEW.username)) THEN
        RAISE EXCEPTION 'username is reserved by a private Drive folder' USING ERRCODE = 'unique_violation';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER trg_users_private_folder_name
    BEFORE INSERT OR UPDATE OF username ON users
    FOR EACH ROW EXECUTE FUNCTION users_private_folder_name();
