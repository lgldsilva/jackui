-- One source tuple, one admitted origin (ADDITIVE).
--
-- A torrent_v1_pieces intent names its source by (source_node_id,
-- source_path, asset_id, asset_version), and its admitted origin is
-- journaled in publication_intent_origins (0016). A ProvenStager binds the
-- tuple it is asked for to that journaled origin
-- (publicationintent.Store.OriginForSource). For that binding to be
-- immutable, a tuple must never map to two different origins — whoever the
-- owner, whatever the state:
--
--   - a new origin row whose tuple is already bound to a DIFFERENT origin is
--     refused (SQLSTATE JKS01), so the newcomer fails at Create and the
--     intents already bound keep resolving; the check runs under a
--     transaction-scoped advisory lock on the tuple, so two concurrent
--     Creates cannot both pass it;
--   - the tuple columns of publication_intents are immutable (source_node_id
--     already is, 0019), and origin rows cannot be updated: neither side of
--     the binding can move after the check.
--
-- The binding is FIRST-COME, across owners and states: the first origin a
-- tuple is bound to keeps it, even after that intent failed (a corrected
-- origin needs a new asset_version), and the refusal tells a later creator
-- that the tuple is taken. Whoever wires intent creation must therefore
-- authorize the tuple for the owner (the node's path namespace) BEFORE
-- Create; this guard keeps the binding immutable, it does not decide who may
-- claim a path. The check relies on READ COMMITTED (a fresh snapshot for the
-- EXISTS after the lock); Store.Create pins that isolation level.
--
-- Rows written before this migration are not re-checked: a tuple already
-- bound to two origins keeps failing closed at lookup (ErrSourceMismatch).
-- Same limit as 0015/0016: the schema owner can disable the triggers.
CREATE FUNCTION publication_intent_origin_binding_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    t publication_intents%ROWTYPE;
BEGIN
    SELECT * INTO t FROM publication_intents WHERE id = NEW.intent_id;
    IF NOT FOUND THEN
        RETURN NEW; -- the foreign key refuses the row
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended(
        concat_ws(E'\x1f', 'publication-source', t.source_node_id, t.source_path, t.asset_id, t.asset_version), 0));
    IF EXISTS (
        SELECT 1 FROM publication_intents i
        JOIN publication_intent_origins o ON o.intent_id = i.id
        WHERE i.id <> NEW.intent_id
          AND i.source_node_id = t.source_node_id AND i.source_path = t.source_path
          AND i.asset_id = t.asset_id AND i.asset_version = t.asset_version
          AND (o.info_hash, o.file_index, o.file_offset, o.file_length)
              IS DISTINCT FROM (NEW.info_hash, NEW.file_index, NEW.file_offset, NEW.file_length)
    ) THEN
        RAISE EXCEPTION 'publication source % on node % is already bound to another origin', t.source_path, t.source_node_id
            USING ERRCODE = 'JKS01';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_publication_intent_origin_binding
    BEFORE INSERT ON publication_intent_origins
    FOR EACH ROW EXECUTE FUNCTION publication_intent_origin_binding_guard();

CREATE FUNCTION publication_intent_origin_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'publication_intent_origins rows are immutable';
END;
$$;

CREATE TRIGGER trg_publication_intent_origin_immutable
    BEFORE UPDATE ON publication_intent_origins
    FOR EACH ROW EXECUTE FUNCTION publication_intent_origin_immutable();

CREATE FUNCTION publication_intents_source_tuple_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.source_path, NEW.asset_id, NEW.asset_version)
       IS DISTINCT FROM (OLD.source_path, OLD.asset_id, OLD.asset_version) THEN
        RAISE EXCEPTION 'publication_intents source path and asset version are immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_publication_intents_source_tuple_immutable
    BEFORE UPDATE ON publication_intents
    FOR EACH ROW EXECUTE FUNCTION publication_intents_source_tuple_immutable();
