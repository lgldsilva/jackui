CREATE TABLE seed_goals (
 user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 info_hash text NOT NULL CHECK(info_hash ~ '^[0-9a-f]{40}$'),
 selected integer[] NOT NULL DEFAULT '{}',
 initial_complete bigint[] NOT NULL DEFAULT '{}',
 pending integer[] NOT NULL DEFAULT '{}',
 progress bytea NOT NULL DEFAULT '\x01',
 generation bigint NOT NULL DEFAULT 1 CHECK(generation > 0),
 torrent_bytes bigint CHECK(torrent_bytes > 0),
 selected_bytes bigint CHECK(selected_bytes > 0),
 seeded_seconds bigint NOT NULL DEFAULT 0 CHECK(seeded_seconds >= 0),
 uploaded_bytes bigint NOT NULL DEFAULT 0 CHECK(uploaded_bytes >= 0),
 history_unknown boolean NOT NULL DEFAULT true,
 uncertain boolean NOT NULL DEFAULT false,
 eligible smallint NOT NULL DEFAULT 0 CHECK(eligible BETWEEN 0 AND 2),
 met_at timestamptz,
 credited_until timestamptz,
 progress_at timestamptz,
 stopped_since timestamptz,
 removed_at timestamptz,
 warned smallint NOT NULL DEFAULT 0 CHECK(warned BETWEEN 0 AND 2),
 reason text NOT NULL DEFAULT '' CHECK(reason IN ('','paused','archived','seed_stopped','seed_not_requested','download_error','missing_files','drive_failed','unknown')),
 PRIMARY KEY(user_id,info_hash)
);
CREATE INDEX seed_goals_hash ON seed_goals(info_hash);
CREATE INDEX seed_goals_expiry ON seed_goals(removed_at) WHERE removed_at IS NOT NULL;
