-- Watch folder ledger (#392): one row per (torrent, resolved destination)
-- a dropped .torrent/.magnet was claimed for. It makes the add restart-safe
-- (claim_token names the file in _processing/) and dedups drops: a torrent
-- already added (or already present) for a destination is never added again.
-- ADDITIVE: older binaries neither read nor write it.
--
-- destination: 'local:<base>' or 'drive:<account>/<logical id>';
-- reason: a fixed code (never a message: it reaches files and notifications);
-- backend_called_at: set before the first add attempt, so a recovery tells
-- "this drop already added it" from "it was already there";
-- attempts: Drive batch runs of the current claim (bounded retries).
CREATE TABLE IF NOT EXISTS watch_folder_items (
    id                BIGSERIAL PRIMARY KEY,
    info_hash         TEXT NOT NULL CHECK (info_hash ~ '^[0-9a-f]{40}$'),
    destination       TEXT NOT NULL CHECK (char_length(destination) BETWEEN 1 AND 1024),
    alias             TEXT NOT NULL CHECK (char_length(alias) BETWEEN 1 AND 32),
    claim_token       TEXT NOT NULL UNIQUE CHECK (claim_token ~ '^[0-9a-f]{16}$'),
    processing_path   TEXT NOT NULL CHECK (char_length(processing_path) BETWEEN 1 AND 4096),
    file_name         TEXT NOT NULL CHECK (char_length(file_name) BETWEEN 1 AND 255),
    subdir            TEXT NOT NULL DEFAULT '' CHECK (char_length(subdir) <= 1100),
    modifiers         TEXT NOT NULL DEFAULT '' CHECK (char_length(modifiers) <= 256),
    state             TEXT NOT NULL CHECK (state IN ('claimed', 'added', 'duplicate', 'failed')),
    reason            TEXT NOT NULL DEFAULT '' CHECK (reason ~ '^[a-z_]{0,40}$'),
    owner_id          INTEGER NOT NULL,
    download_id       INTEGER,
    total_size        BIGINT NOT NULL DEFAULT 0 CHECK (total_size >= 0),
    file_count        INTEGER NOT NULL DEFAULT 0 CHECK (file_count >= 0),
    failed_files      INTEGER NOT NULL DEFAULT 0 CHECK (failed_files >= 0),
    backend_called_at TIMESTAMPTZ,
    attempts          INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (info_hash, destination)
);
