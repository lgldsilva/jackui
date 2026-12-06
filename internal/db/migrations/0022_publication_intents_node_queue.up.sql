-- A node's claimable publication intents, oldest first (ADDITIVE).
--
-- publicationintent.Store.ClaimableForNode runs on every worker poll; the
-- journal keeps finished intents forever, so the listing is indexed on the
-- node and the queue order over the claimable states only.
CREATE INDEX idx_publication_intents_node_queue
    ON publication_intents (source_node_id, created_at, id)
    WHERE state IN ('staged', 'publishing', 'remote_created');
