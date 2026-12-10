ALTER TABLE publication_intents DROP CONSTRAINT IF EXISTS publication_intents_target_node_chk;
ALTER TABLE publication_intents DROP COLUMN IF EXISTS target_node_id;
