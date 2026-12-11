-- While Google Drive throttles one account (a rate limit, or the 750 GB a day
-- an account may upload), a node's publication worker pauses that account's
-- uploads and keeps going with the others: nothing fails, the uploads resume
-- by themselves. This table lets every node show the pause on the owner's
-- pack cards (GET /api/publication/packs), whichever node the user browses
-- (ADDITIVE: older binaries neither read nor write it).
--
-- throttled_until: when the node tries that account again;
-- reason: Drive's reason code, from a fixed set (never a message).
CREATE TABLE IF NOT EXISTS publication_node_throttles (
    node_id         TEXT NOT NULL CHECK (char_length(node_id) BETWEEN 1 AND 64),
    account_id      TEXT NOT NULL CHECK (char_length(account_id) BETWEEN 1 AND 320),
    throttled_until TIMESTAMPTZ NOT NULL,
    reason          TEXT NOT NULL DEFAULT ''
        CHECK (char_length(reason) <= 64 AND reason ~ '^[A-Za-z_]*$'),
    PRIMARY KEY (node_id, account_id)
);
