-- Logical publication destinations of a Drive account: an intent names
-- (target account, logical destination) and the Drive adapter writes only
-- into the folder (and shared drive, when set) this row maps them to.
-- Disabling a row stops every resolution (new uploads AND the readback of
-- objects already published there); rows are managed by an operator.
-- folder_id is the real Drive id: the "root" alias is refused here and by the guard.
CREATE TABLE IF NOT EXISTS publication_drive_destinations (
    account_id TEXT NOT NULL CHECK (char_length(account_id) > 0 AND account_id = btrim(account_id)),
    logical_id TEXT NOT NULL CHECK (char_length(logical_id) > 0 AND logical_id = btrim(logical_id)),
    folder_id  TEXT NOT NULL CHECK (char_length(folder_id) > 0 AND folder_id <> 'root' AND folder_id = btrim(folder_id)),
    drive_id   TEXT NOT NULL DEFAULT '' CHECK (drive_id = btrim(drive_id)),
    enabled    BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, logical_id)
);
