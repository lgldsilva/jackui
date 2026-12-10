DROP TABLE IF EXISTS publication_shared_metainfo;
DROP TABLE IF EXISTS publication_nodes;

CREATE OR REPLACE FUNCTION publication_intents_source_node_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.source_node_id IS DISTINCT FROM OLD.source_node_id THEN
        RAISE EXCEPTION 'publication_intents.source_node_id is immutable';
    END IF;
    RETURN NEW;
END;
$$;

ALTER TABLE publication_intents DROP CONSTRAINT IF EXISTS publication_intents_target_node_chk;
ALTER TABLE publication_intents DROP COLUMN IF EXISTS target_node_id;
