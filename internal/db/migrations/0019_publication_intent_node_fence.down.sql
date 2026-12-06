DROP TRIGGER IF EXISTS trg_publication_intents_node_fence ON publication_intents;
DROP FUNCTION IF EXISTS publication_intents_node_fence();
DROP FUNCTION IF EXISTS node_lease_assert_live(TEXT, TEXT, BIGINT);
DROP TRIGGER IF EXISTS trg_publication_intents_source_node_immutable ON publication_intents;
DROP FUNCTION IF EXISTS publication_intents_source_node_immutable();
ALTER TABLE publication_intents
    DROP CONSTRAINT IF EXISTS publication_intents_lease_node_chk,
    DROP CONSTRAINT IF EXISTS publication_intents_source_node_id_chk,
    DROP COLUMN IF EXISTS lease_node_epoch,
    DROP COLUMN IF EXISTS lease_node_instance;
