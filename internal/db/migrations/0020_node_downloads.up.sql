-- 0020: node-owned download jobs (EXPERIMENTAL, not wired).
--
-- A separate table, NOT a column on the legacy downloads queue: binaries that
-- predate it never see these jobs, so a mixed-version rollout cannot have an
-- old worker pick up a job that belongs to another node. Each job belongs to
-- one node forever (node_id is immutable: there is no automatic takeover of
-- another node's local staging). Within the node, a job is claimed by one
-- node INSTANCE (claim_instance + claim_epoch from node_instances, 0018); a
-- restarted instance (higher epoch) may re-claim its predecessor's active
-- jobs, with a new fencing_token for its external effects.
--
-- Every write under a claim is fenced by node_lease_assert_live (0019): the
-- claim must name the node's CURRENT live instance, and may only move to a
-- newer epoch with a higher fencing token. Raw SQL goes through the same
-- triggers. Consequently an active job whose holder died cannot be changed
-- (not even cancelled by an operator) until the node's next instance
-- re-claims it. The database cannot authenticate the WRITER: anyone with write
-- access can copy the live (instance_id, epoch) from node_instances and act
-- under it; the guards keep ownership monotonic, not secret. The schema
-- owner can still disable the triggers.
--
-- The live-job unique index is per exact file_index, like the legacy queue:
-- a whole-torrent (-2), best-file (-1) and a specific file of the same
-- torrent may be live together.
CREATE TABLE node_downloads (
    id BIGSERIAL PRIMARY KEY,
    node_id TEXT NOT NULL CHECK (node_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    user_id BIGINT NOT NULL CHECK (user_id >= 0),
    info_hash TEXT NOT NULL CHECK (info_hash ~ '^[0-9a-f]{40}$'),
    -- -1 = "best file", -2 = "whole torrent" (the legacy queue's sentinels).
    file_index INTEGER NOT NULL CHECK (file_index >= -2),
    state TEXT NOT NULL CHECK (state IN ('queued', 'active', 'completed', 'failed', 'cancelled')),
    claim_instance TEXT,
    claim_epoch BIGINT,
    fencing_token BIGINT NOT NULL DEFAULT 0 CHECK (fencing_token >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CHECK ((claim_instance IS NULL) = (claim_epoch IS NULL)),
    CHECK (claim_instance IS NULL OR (char_length(btrim(claim_instance)) > 0 AND claim_epoch > 0 AND fencing_token > 0)),
    -- queued = never claimed; active = claimed. Terminal states keep the
    -- claim that finished them as a record.
    CHECK (state <> 'queued' OR claim_instance IS NULL),
    CHECK (state <> 'active' OR claim_instance IS NOT NULL)
);

-- One live job per (node, user, torrent, file); a finished one frees the slot.
CREATE UNIQUE INDEX node_downloads_live_uq ON node_downloads (node_id, user_id, info_hash, file_index)
    WHERE state IN ('queued', 'active');
CREATE INDEX node_downloads_claim_idx ON node_downloads (node_id, created_at, id)
    WHERE state IN ('queued', 'active');

-- Trigger names are numbered because PostgreSQL fires BEFORE triggers in name
-- order: the ownership guard (precise P0001) runs before the node fence (JKN01).
--
-- Ownership guard (P0001 on refusal): a job's node and identity (id, user,
-- torrent, file, queue position) never change; a claim, once
-- set, is never dropped and only ever moves to a NEWER epoch together with a
-- HIGHER fencing token; the token never changes otherwise; a finished job
-- (completed/failed/cancelled) is final. The epoch comparison is NULL-safe on
-- purpose: dropping a claim reads as epoch 0, which is never newer, so it is
-- refused like any other regression (a plain comparison would yield NULL and
-- let it through).
CREATE FUNCTION node_downloads_ownership_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    reclaimed BOOLEAN := NEW.claim_instance IS DISTINCT FROM OLD.claim_instance
                         OR NEW.claim_epoch IS DISTINCT FROM OLD.claim_epoch;
BEGIN
    IF NEW.node_id IS DISTINCT FROM OLD.node_id THEN
        RAISE EXCEPTION 'node_downloads.node_id is immutable';
    END IF;
    IF (NEW.id, NEW.user_id, NEW.info_hash, NEW.file_index, NEW.created_at)
       IS DISTINCT FROM (OLD.id, OLD.user_id, OLD.info_hash, OLD.file_index, OLD.created_at) THEN
        RAISE EXCEPTION 'node_downloads: a job''s identity (id, user, torrent, file, queue position) is immutable';
    END IF;
    -- No separate reclaim test needed: every reclaim must raise the token.
    IF OLD.state IN ('completed', 'failed', 'cancelled') AND (NEW.state IS DISTINCT FROM OLD.state
       OR NEW.fencing_token IS DISTINCT FROM OLD.fencing_token) THEN
        RAISE EXCEPTION 'node_downloads: a finished job is final';
    END IF;
    IF reclaimed AND (COALESCE(NEW.claim_epoch, 0) <= COALESCE(OLD.claim_epoch, 0) OR NEW.fencing_token <= OLD.fencing_token) THEN
        RAISE EXCEPTION 'node_downloads claim may only move to a newer epoch with a higher fencing token';
    END IF;
    IF NOT reclaimed AND NEW.fencing_token IS DISTINCT FROM OLD.fencing_token THEN
        RAISE EXCEPTION 'node_downloads.fencing_token only changes with a new claim';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_node_downloads_1_ownership_guard
    BEFORE UPDATE ON node_downloads
    FOR EACH ROW EXECUTE FUNCTION node_downloads_ownership_guard();

-- The fence covers what a claim holder does: a job born claimed, a claim
-- being set or moved, and any write to an ACTIVE job. A finished row is
-- guarded as final above, so maintenance on it does not need the (possibly
-- long dead) instance that finished it.
CREATE FUNCTION node_downloads_node_fence() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.claim_instance IS NOT NULL AND (TG_OP = 'INSERT' OR OLD.state = 'active'
       OR NEW.claim_instance IS DISTINCT FROM OLD.claim_instance OR NEW.claim_epoch IS DISTINCT FROM OLD.claim_epoch) THEN
        PERFORM node_lease_assert_live(NEW.node_id, NEW.claim_instance, NEW.claim_epoch);
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_node_downloads_2_node_fence
    BEFORE INSERT OR UPDATE ON node_downloads
    FOR EACH ROW EXECUTE FUNCTION node_downloads_node_fence();

-- An active job is never deleted out from under its claim holder.
CREATE FUNCTION node_downloads_no_delete_active() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.state = 'active' THEN
        RAISE EXCEPTION 'node_downloads: an active job cannot be deleted';
    END IF;
    RETURN OLD;
END;
$$;

CREATE TRIGGER trg_node_downloads_no_delete_active
    BEFORE DELETE ON node_downloads
    FOR EACH ROW EXECUTE FUNCTION node_downloads_no_delete_active();

-- TRUNCATE fires no row triggers: refuse it while any job is active (an idle
-- queue may still be emptied, which the test helpers rely on).
CREATE FUNCTION node_downloads_no_truncate_active() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM node_downloads WHERE state = 'active') THEN
        RAISE EXCEPTION 'node_downloads: cannot truncate while a job is active';
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER trg_node_downloads_no_truncate_active
    BEFORE TRUNCATE ON node_downloads
    FOR EACH STATEMENT EXECUTE FUNCTION node_downloads_no_truncate_active();
