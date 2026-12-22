-- What one user asked for one torrent, whatever number of `downloads` rows
-- (files) it has. NULL = not asked, so the default applies; 0 = asked for no
-- limit. Limits are bytes per second. info_hash is lower case.
-- (ADDITIVE: older binaries neither read nor write it. A row they leave behind
-- when they delete a download is discarded when the torrent is added again.)
CREATE TABLE IF NOT EXISTS torrent_prefs (
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    info_hash  TEXT   NOT NULL CHECK (info_hash = lower(info_hash)),
    down_limit BIGINT CHECK (down_limit >= 0),
    up_limit   BIGINT CHECK (up_limit >= 0),
    PRIMARY KEY (user_id, info_hash)
);

-- A torrent is looked up whatever the case of its stored hash: older releases
-- stored it as it was sent.
CREATE INDEX IF NOT EXISTS idx_dl_lower_hash ON downloads (lower(info_hash), user_id, file_index);
