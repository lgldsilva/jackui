-- Multi-file packs publish into Drive folders keeping the torrent's layout
-- (#356): <destination>/<torrent name>/<dirs...>/<display_name>.
--
-- remote_dir is the folder path under the destination, components joined by
-- '/'; '' publishes straight into the destination folder (single-file
-- torrents and every intent written before this column). Each component
-- obeys the display_name rule (0026): non-empty, no control character, never
-- "." or "..".
ALTER TABLE publication_intents
    ADD COLUMN IF NOT EXISTS remote_dir TEXT NOT NULL DEFAULT ''
    CHECK (remote_dir = '' OR (char_length(remote_dir) <= 4096
           AND remote_dir !~ '[\x01-\x1f\x7f-\x9f]'
           AND remote_dir !~ '(^|/)(\.{1,2})?(/|$)'));

-- The Drive folders created for those paths. A folder id is pre-generated
-- and journaled BEFORE the create (like publication_drive_uploads), so a
-- retried create converges on the same folder; parent_id is the folder it
-- must stay in (the destination folder for a top-level path), re-checked on
-- every use. root_folder_id is the destination folder the chain hangs from:
-- a logical destination remapped to another folder starts a fresh chain.
-- A journaled folder found trashed or moved is replaced (compare-and-set on
-- folder_id) by the next NEW upload; files already in it fail readback.
CREATE TABLE IF NOT EXISTS publication_drive_folders (
    account_id TEXT NOT NULL CHECK (char_length(account_id) > 0),
    destination_id TEXT NOT NULL CHECK (char_length(destination_id) > 0),
    root_folder_id TEXT NOT NULL CHECK (char_length(root_folder_id) > 0),
    path TEXT NOT NULL CHECK (char_length(path) > 0),
    folder_id TEXT NOT NULL CHECK (char_length(folder_id) > 0),
    parent_id TEXT NOT NULL CHECK (char_length(parent_id) > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, destination_id, root_folder_id, path),
    UNIQUE (account_id, folder_id)
);
