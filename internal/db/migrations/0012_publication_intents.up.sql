-- Isolated additive publication journal. Legacy download/transfer reconcilers
-- do not query these tables, so older binaries cannot mistake intents for jobs.
CREATE TABLE publication_intents (
    id TEXT PRIMARY KEY,
    idempotency_key TEXT NOT NULL CHECK (idempotency_key <> ''),
    -- Historical principal identifier is retained as an audit value. No FK:
    -- deleting a user must not erase/block the durable publication journal.
    owner_id BIGINT NOT NULL,
    source_node_id TEXT NOT NULL CHECK (source_node_id <> ''),
    source_path TEXT NOT NULL CHECK (source_path <> ''),
    asset_id TEXT NOT NULL CHECK (asset_id <> ''),
    asset_version TEXT NOT NULL CHECK (asset_version <> ''),
    destination_id TEXT NOT NULL CHECK (destination_id <> ''),
    target_account_id TEXT NOT NULL CHECK (target_account_id <> ''),
    content_size BIGINT NOT NULL CHECK (content_size >= 0),
    content_digest_algorithm TEXT NOT NULL CHECK (content_digest_algorithm IN ('md5', 'sha1', 'sha256')),
    content_digest TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('staged', 'publishing', 'remote_created', 'remote_verified', 'failed')),
    revision BIGINT NOT NULL CHECK (revision > 0),
    remote_account_id TEXT,
    remote_object_id TEXT,
    remote_version TEXT,
    remote_checksum_algorithm TEXT,
    remote_checksum TEXT,
    verification_method TEXT,
    verification_algorithm TEXT,
    verification_digest TEXT,
    verified_at TIMESTAMPTZ,
    lease_owner TEXT,
    lease_expires_at TIMESTAMPTZ,
    fencing_token BIGINT NOT NULL DEFAULT 0 CHECK (fencing_token >= 0),
    failure TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, destination_id, idempotency_key),
    UNIQUE (owner_id, destination_id, asset_id, asset_version),
    CHECK (
        (content_digest_algorithm = 'md5' AND content_digest ~ '^[0-9a-fA-F]{32}$') OR
        (content_digest_algorithm = 'sha1' AND content_digest ~ '^[0-9a-fA-F]{40}$') OR
        (content_digest_algorithm = 'sha256' AND content_digest ~ '^[0-9a-fA-F]{64}$')
    ),
    CHECK ((remote_account_id IS NULL) = (remote_object_id IS NULL)),
    CHECK ((remote_checksum_algorithm IS NULL) = (remote_checksum IS NULL)),
    CHECK ((remote_checksum_algorithm IS NULL) OR
        (remote_checksum_algorithm = 'md5' AND remote_checksum ~ '^[0-9a-fA-F]{32}$') OR
        (remote_checksum_algorithm = 'sha1' AND remote_checksum ~ '^[0-9a-fA-F]{40}$') OR
        (remote_checksum_algorithm = 'sha256' AND remote_checksum ~ '^[0-9a-fA-F]{64}$')),
    CHECK ((remote_version IS NULL) OR remote_version <> ''),
    CHECK ((state NOT IN ('remote_created', 'remote_verified')) OR
        (remote_account_id IS NOT NULL AND remote_account_id <> '' AND remote_object_id IS NOT NULL AND remote_object_id <> '')),
    CHECK (
        (state <> 'remote_verified') OR
        (remote_version IS NOT NULL AND verification_method IS NOT NULL AND verification_method = 'exact_version_full_read' AND
         verification_algorithm IS NOT NULL AND verification_algorithm = content_digest_algorithm AND
         verification_digest IS NOT NULL AND verification_digest = content_digest AND verified_at IS NOT NULL)
    ),
    CHECK ((verification_algorithm IS NULL) = (verification_digest IS NULL)),
    CHECK ((verification_method IS NULL) = (verification_digest IS NULL)),
    CHECK ((lease_owner IS NULL) = (lease_expires_at IS NULL)),
    CHECK ((lease_owner IS NULL) OR (lease_owner <> '' AND fencing_token > 0)),
    CHECK ((state <> 'failed') OR (failure IS NOT NULL AND failure <> ''))
);
CREATE INDEX idx_publication_intents_state_updated ON publication_intents(state, updated_at);
CREATE INDEX idx_publication_intents_lease_expiry ON publication_intents(lease_expires_at) WHERE lease_expires_at IS NOT NULL;
CREATE UNIQUE INDEX idx_publication_intents_remote_identity
    ON publication_intents(remote_account_id, remote_object_id, remote_version)
    WHERE remote_account_id IS NOT NULL AND remote_object_id IS NOT NULL AND remote_version IS NOT NULL;

-- Visibility is an independent observation by each node, not a single intent
-- state: one verified remote object may be visible in zero, one, or many mounts.
CREATE TABLE publication_visibility (
    intent_id TEXT NOT NULL REFERENCES publication_intents(id),
    node_id TEXT NOT NULL CHECK (node_id <> ''),
    status TEXT NOT NULL CHECK (status IN ('visible', 'unavailable', 'stale')),
    remote_account_id TEXT,
    remote_object_id TEXT,
    remote_version TEXT,
    evidence_method TEXT,
    evidence_algorithm TEXT,
    evidence_digest TEXT,
    -- Ordering key supplied by the observing node (monotonic per intent+node).
    -- observed_at is informational only: receipt time and skewed node clocks
    -- must not decide which observation wins.
    observation_seq BIGINT NOT NULL CHECK (observation_seq > 0),
    observed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (intent_id, node_id),
    CHECK ((status <> 'visible') OR
        (remote_account_id IS NOT NULL AND remote_account_id <> '' AND remote_object_id IS NOT NULL AND remote_object_id <> '' AND
         remote_version IS NOT NULL AND remote_version <> '' AND evidence_method = 'exact_version_full_read' AND
         evidence_algorithm IS NOT NULL AND evidence_algorithm IN ('md5','sha1','sha256') AND evidence_digest IS NOT NULL)),
    CHECK ((status <> 'visible') OR
        (evidence_algorithm = 'md5' AND evidence_digest ~ '^[0-9a-fA-F]{32}$') OR
        (evidence_algorithm = 'sha1' AND evidence_digest ~ '^[0-9a-fA-F]{40}$') OR
        (evidence_algorithm = 'sha256' AND evidence_digest ~ '^[0-9a-fA-F]{64}$')),
    CHECK ((evidence_algorithm IS NULL) = (evidence_digest IS NULL)),
    CHECK ((evidence_method IS NULL) = (evidence_digest IS NULL))
);
CREATE INDEX idx_publication_visibility_node_status ON publication_visibility(node_id, status, observed_at);
