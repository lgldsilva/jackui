-- Orders supersede the defaults of batches already admitted, never future ones.
CREATE TABLE publication_pack_seed_orders (
    owner_id bigint NOT NULL,
    info_hash text NOT NULL,
    account_id text NOT NULL,
    logical_id text NOT NULL,
    generation bigint NOT NULL,
    requested boolean NOT NULL,
    PRIMARY KEY (owner_id, info_hash, account_id, logical_id)
);

-- Domain names supplied by this owner. Do not copy a global swarm's
-- announcement URLs, which may belong to a different account.
CREATE TABLE publication_tracker_domains (
    owner_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    info_hash text NOT NULL,
    domain text NOT NULL,
    PRIMARY KEY(owner_id, info_hash, domain)
);

-- The lock holder reports the Drive seed worker separately from uploads.
CREATE TABLE publication_seed_worker (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    node_id text NOT NULL,
    seen_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
