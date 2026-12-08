-- node_instances: the node-identity lease (internal/nodelease). One row per
-- node_id; at most one live instance holds it. epoch grows on every
-- acquisition and is never reset by Release (the row is kept), so node-scoped
-- writes can fence on (node_id, instance_id, epoch). Additive and isolated:
-- no existing table references it and nothing in the server consumes it yet.
-- The epoch is NOT restore-proof: a restore from an older snapshot regresses
-- it with the snapshot (a separate, fenced recovery operation). The guards
-- below protect epoch MONOTONICITY against writers outside internal/nodelease
-- (UPDATE, DELETE, TRUNCATE); they do not enforce lease exclusion (a raw
-- UPDATE can still rewrite lease_expires_at), and an owner can still disable
-- triggers or drop the table.
CREATE TABLE node_instances (
    node_id          TEXT PRIMARY KEY CHECK (node_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    instance_id      TEXT NOT NULL CHECK (char_length(btrim(instance_id)) > 0),
    epoch            BIGINT NOT NULL CHECK (epoch > 0),
    lease_expires_at TIMESTAMPTZ NOT NULL,
    acquired_at      TIMESTAMPTZ NOT NULL,
    renewed_at       TIMESTAMPTZ NOT NULL
);

-- The epoch must never move backwards or sideways through an UPDATE: only a
-- takeover (instance change) may advance it, and by exactly one.
CREATE FUNCTION node_instances_epoch_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.node_id <> OLD.node_id THEN
        RAISE EXCEPTION 'node_instances: node_id is immutable';
    END IF;
    IF NEW.instance_id = OLD.instance_id AND NEW.epoch <> OLD.epoch THEN
        RAISE EXCEPTION 'node_instances: epoch changed without a takeover';
    END IF;
    IF NEW.instance_id <> OLD.instance_id AND NEW.epoch <> OLD.epoch + 1 THEN
        RAISE EXCEPTION 'node_instances: a takeover must advance the epoch by exactly one';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_node_instances_epoch_guard
    BEFORE UPDATE ON node_instances
    FOR EACH ROW EXECUTE FUNCTION node_instances_epoch_guard();

-- Deleting a row would let the next Acquire restart the node at epoch 1.
CREATE FUNCTION node_instances_no_delete() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'node_instances: rows are permanent (deleting one would reset its epoch)';
END;
$$;

CREATE TRIGGER trg_node_instances_no_delete
    BEFORE DELETE ON node_instances
    FOR EACH ROW EXECUTE FUNCTION node_instances_no_delete();

CREATE TRIGGER trg_node_instances_no_truncate
    BEFORE TRUNCATE ON node_instances
    FOR EACH STATEMENT EXECUTE FUNCTION node_instances_no_delete();
