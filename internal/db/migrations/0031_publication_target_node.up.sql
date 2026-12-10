-- The node a user explicitly picked to run a direct (swarm) publication
-- (ADDITIVE). NULL is "automatic": the node that received the request runs
-- it, as before this column.
--
-- An intent is claimed, and its leased writes fenced (0019), on
-- source_node_id, which is immutable. Picking a node therefore pins
-- source_node_id to it at creation; target_node_id only records that the
-- pin was the user's choice. The CHECK keeps the two from ever disagreeing,
-- so a target can never strand an intent that no node could claim.
ALTER TABLE publication_intents
    ADD COLUMN IF NOT EXISTS target_node_id TEXT;

ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_target_node_chk
    CHECK (target_node_id IS NULL OR target_node_id = source_node_id);
