CREATE TABLE seed_goals (
 user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 info_hash text NOT NULL CHECK(info_hash ~ '^[0-9a-f]{40}$'),
 selected integer[] NOT NULL DEFAULT '{}',
 whole_earned boolean NOT NULL DEFAULT false,
 last_valid_at timestamptz,
 continuity bigint NOT NULL DEFAULT 0,
 initial_incomplete bigint[] NOT NULL DEFAULT '{}',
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

-- A repeatable-read snapshot cannot lock a row that hasn't been inserted yet.
-- Keep the insert fence separate from the ledger so enqueue only serializes
-- with the final validation. A pack transaction changes the fence only once per owner/hash.
CREATE TABLE seed_selection_fences (
 user_id bigint NOT NULL,
 info_hash text NOT NULL,
 writer xid8 NOT NULL DEFAULT pg_current_xact_id(),
 PRIMARY KEY (user_id, info_hash)
);

-- S1192: the swarm path pattern lives here so triggers and the fence function
-- reference one definition instead of repeating the literal.
CREATE FUNCTION seed_source_is_swarm(path text) RETURNS boolean
 LANGUAGE sql IMMUTABLE PARALLEL SAFE RETURNS NULL ON NULL INPUT
 AS $$ SELECT path LIKE 'swarm/%' $$;

CREATE FUNCTION seed_selection_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 uid bigint;
 h text;
BEGIN
 IF TG_TABLE_NAME = 'downloads' THEN
   uid := NEW.user_id;
   h := lower(NEW.info_hash);
 ELSIF TG_TABLE_NAME = 'publication_intents' THEN
   uid := NEW.owner_id;
   h := split_part(NEW.source_path,'/',2);
 ELSE
   SELECT owner_id,split_part(source_path,'/',2) INTO uid,h
   FROM publication_intents WHERE id=NEW.intent_id AND seed_source_is_swarm(source_path);
 END IF;
 IF uid IS NOT NULL AND h ~ '^[0-9a-f]{40}$' THEN
   INSERT INTO seed_selection_fences(user_id,info_hash) VALUES(uid,h)
   ON CONFLICT (user_id,info_hash) DO UPDATE SET writer=excluded.writer
   WHERE seed_selection_fences.writer<>excluded.writer;
 END IF;
 RETURN NULL;
END $$;
CREATE TRIGGER seed_selection_local AFTER INSERT OR UPDATE OF user_id,info_hash,file_index,keep_seeding ON downloads
 FOR EACH ROW EXECUTE FUNCTION seed_selection_changed();
CREATE TRIGGER seed_selection_drive AFTER INSERT OR UPDATE OF owner_id,source_path ON publication_intents
 FOR EACH ROW WHEN (seed_source_is_swarm(NEW.source_path)) EXECUTE FUNCTION seed_selection_changed();
CREATE TRIGGER seed_selection_restage AFTER UPDATE OF state ON publication_intents
 FOR EACH ROW WHEN (seed_source_is_swarm(NEW.source_path) AND OLD.state='failed' AND NEW.state<>'failed')
 EXECUTE FUNCTION seed_selection_changed();
CREATE TRIGGER seed_selection_archive AFTER INSERT ON publication_intent_archives
 FOR EACH ROW EXECUTE FUNCTION seed_selection_changed();

-- Indexed membership lets each Drive close settle just its own index. The
-- bulk fold materializes the selected array and progress blob independently.
CREATE TABLE seed_goal_indices (
 user_id bigint NOT NULL,
 info_hash text NOT NULL,
 file_index integer NOT NULL,
 PRIMARY KEY(user_id,info_hash,file_index),
 FOREIGN KEY(user_id,info_hash) REFERENCES seed_goals ON DELETE CASCADE
);
CREATE FUNCTION seed_goal_index_selection() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='UPDATE' THEN
   IF OLD.selected=NEW.selected THEN RETURN NULL; END IF;
   -- A resolved whole selection replaces -2; expiry can replace all indices.
   DELETE FROM seed_goal_indices WHERE user_id=NEW.user_id AND info_hash=NEW.info_hash;
 END IF;
 INSERT INTO seed_goal_indices SELECT NEW.user_id,NEW.info_hash,unnest(NEW.selected);
 RETURN NULL;
END $$;
CREATE TRIGGER seed_goal_index_selection AFTER INSERT OR UPDATE OF selected ON seed_goals
 FOR EACH ROW EXECUTE FUNCTION seed_goal_index_selection();
