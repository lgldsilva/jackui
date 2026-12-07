-- 0019: node ownership of publication intents (EXPERIMENTAL, not wired).
--
-- An intent's bytes live on its source node, so only a live instance of that
-- node (node_instances, 0018) may hold the intent lease. Claim records the
-- claiming node lease (instance + epoch) on the row, and every write that
-- leaves an intent lease in place is fenced HERE, in the database, on that
-- node lease still being live (the Drive upload journal, which never updates
-- the intent, opts in with a no-op touch of the leased row; raw SQL on that
-- journal is NOT fenced): a node takeover (restart, duplicate process)
-- fences the old instance's commits even while its intent lease (owner,
-- fencing token, expiry) still looks valid. Raw SQL goes through the same
-- trigger; the schema owner can still disable it.
--
-- What this does NOT do: stop the old instance's external effects (Drive
-- calls already in flight), or survive a restore that rolls node_instances
-- back (0018).

-- Intent leases taken before this migration name no node instance. They are
-- cleared: their holders fail closed (ErrLeaseLost) on their next leased
-- write and must claim again with a node lease. Pre-0019 binaries cannot
-- claim at all afterwards: the fence trigger refuses a lease without a live
-- node (JKN01); the CHECK below is the backstop if that trigger is disabled.
UPDATE publication_intents SET lease_owner = NULL, lease_expires_at = NULL,
    revision = revision + 1, updated_at = clock_timestamp()
    WHERE lease_owner IS NOT NULL;

-- The node columns stay after Release (a record of the last claimer); a
-- lease without them is refused.
ALTER TABLE publication_intents
    ADD COLUMN lease_node_instance TEXT,
    ADD COLUMN lease_node_epoch BIGINT,
    ADD CONSTRAINT publication_intents_lease_node_chk CHECK (
        (lease_node_instance IS NULL) = (lease_node_epoch IS NULL)
        AND (lease_node_instance IS NULL OR (char_length(btrim(lease_node_instance)) > 0 AND lease_node_epoch > 0))
        AND (lease_owner IS NULL OR lease_node_instance IS NOT NULL)
    );

-- source_node_id must be a node identity a node lease can hold (the 0018
-- node_id rule), or no instance could ever claim the intent. Existing rows
-- that do not conform stop the migration (fail closed, as in 0017) rather
-- than be silently stranded or rewritten.
DO $$
DECLARE
    bad BIGINT;
BEGIN
    SELECT count(*) INTO bad FROM publication_intents WHERE source_node_id !~ '^[a-z0-9][a-z0-9-]{0,62}$';
    IF bad > 0 THEN
        RAISE EXCEPTION '0019: % publication intent(s) have a source_node_id that is not a valid node id', bad;
    END IF;
END;
$$;

ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_source_node_id_chk CHECK (source_node_id ~ '^[a-z0-9][a-z0-9-]{0,62}$');

-- source_node_id is immutable: moving an intent to another node would let
-- that node's lease pass the fence for bytes it does not hold.
CREATE FUNCTION publication_intents_source_node_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.source_node_id IS DISTINCT FROM OLD.source_node_id THEN
        RAISE EXCEPTION 'publication_intents.source_node_id is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_publication_intents_source_node_immutable
    BEFORE UPDATE ON publication_intents
    FOR EACH ROW EXECUTE FUNCTION publication_intents_source_node_immutable();

-- The fence. The node row is locked FOR SHARE first and its expiry judged in
-- a SECOND statement: when the lock wait ends with the blocker committing
-- WITHOUT changing the row, PostgreSQL does not re-evaluate the first
-- statement's WHERE, so an expiry test there could pass a lease that expired
-- during the wait. The share lock lasts until this transaction ends, so a
-- takeover (nodelease.Acquire) waits for the fenced commit. SQLSTATE JKN01 is
-- mapped to ErrLeaseLost by the Go stores. Shared by every node-scoped table
-- (publication intents here, node_downloads in 0020) so the rule cannot
-- drift between them.
CREATE FUNCTION node_lease_assert_live(p_node TEXT, p_instance TEXT, p_epoch BIGINT) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    live BOOLEAN;
BEGIN
    PERFORM 1 FROM node_instances
        WHERE node_id = p_node AND instance_id = p_instance AND epoch = p_epoch
        FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION USING ERRCODE = 'JKN01',
            MESSAGE = 'node-scoped write is not held by the current instance of its node';
    END IF;
    SELECT lease_expires_at > clock_timestamp() INTO live FROM node_instances WHERE node_id = p_node;
    IF NOT live THEN
        RAISE EXCEPTION USING ERRCODE = 'JKN01',
            MESSAGE = 'node-scoped write: the node lease expired';
    END IF;
END;
$$;

CREATE FUNCTION publication_intents_node_fence() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.lease_owner IS NOT NULL THEN
        PERFORM node_lease_assert_live(NEW.source_node_id, NEW.lease_node_instance, NEW.lease_node_epoch);
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_publication_intents_node_fence
    BEFORE INSERT OR UPDATE ON publication_intents
    FOR EACH ROW EXECUTE FUNCTION publication_intents_node_fence();
