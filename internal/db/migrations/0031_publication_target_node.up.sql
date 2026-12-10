-- Picking the node that runs a direct (swarm) publication (ADDITIVE).
--
-- 1. target_node_id: the node a user explicitly picked; NULL is "automatic"
--    (the node that received the request runs it, as before this column).
--    An intent is claimed, and its leased writes fenced (0019), on
--    source_node_id, so a pick pins source_node_id at creation and
--    target_node_id only records that it was the user's choice. The CHECK
--    keeps the two from ever disagreeing: a target can never strand an
--    intent that no node could claim.
ALTER TABLE publication_intents
    ADD COLUMN IF NOT EXISTS target_node_id TEXT;

ALTER TABLE publication_intents
    DROP CONSTRAINT IF EXISTS publication_intents_target_node_chk;
ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_target_node_chk
    CHECK (target_node_id IS NULL OR target_node_id = source_node_id);

-- 2. source_node_id stays immutable (0019) with ONE exception: a CANCELLED
--    swarm intent that holds no lease and recorded no remote object may be
--    staged again on another node (the user re-asked with another pick, e.g.
--    because the first node is gone). A swarm source reads from peers, not
--    from the old node's disk, and nothing on the old node is fenced by a
--    lease the row no longer records.
CREATE OR REPLACE FUNCTION publication_intents_source_node_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.source_node_id IS DISTINCT FROM OLD.source_node_id THEN
        IF OLD.state = 'failed' AND OLD.failure = 'cancelled'
           AND OLD.lease_owner IS NULL AND NEW.lease_owner IS NULL
           AND OLD.remote_object_id IS NULL AND NEW.remote_object_id IS NULL
           AND OLD.source_path LIKE 'swarm/%' AND NEW.state = 'staged' THEN
            RETURN NEW;
        END IF;
        RAISE EXCEPTION 'publication_intents.source_node_id is immutable';
    END IF;
    RETURN NEW;
END;
$$;

-- 3. What each publication node can run, announced by the node at start:
--    only a node with direct publication on may be picked for a swarm
--    intent (another would retry it forever).
CREATE TABLE IF NOT EXISTS publication_nodes (
    node_id        TEXT PRIMARY KEY CHECK (node_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    direct_enabled BOOLEAN NOT NULL,
    announced_at   TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

-- 4. The .torrent of a swarm intent created for ANOTHER node, written by the
--    node that resolved it, so the picked node needs no DHT/tracker fetch of
--    its own. Keyed by infohash: the stager still admits the document
--    against the journaled origin (the infohash binds the info dict). Bound
--    like publicationpieces.MaxMetainfoBytes.
CREATE TABLE IF NOT EXISTS publication_shared_metainfo (
    info_hash  TEXT PRIMARY KEY CHECK (info_hash ~ '^[0-9a-f]{40}$'),
    doc        BYTEA NOT NULL CHECK (octet_length(doc) BETWEEN 1 AND 8388608),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
