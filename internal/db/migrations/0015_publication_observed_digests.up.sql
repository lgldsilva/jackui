-- Observed-digest journal (torrent_v1_pieces evidence), ADDITIVE and ISOLATED.
-- One row per COMPLETE ObservedPass (internal/publicationintent/observed.go)
-- of one intent file origin: the SHA-256 observed over exactly file_length
-- bytes that one admitted body delivered at the upload boundary. Every row is
-- BOUND TO THE JOURNALED DRIVE REVISION: destination_id, idempotency_key and
-- drive_revision_id are copied from the intent and verified, inside the
-- recording transaction, against publication_drive_uploads (0013) — so a
-- journaled digest is always evidence about one exact, journaled revision.
-- KEY SEMANTICS: THIS table's idempotency_key is the intent's CLIENT request
-- key (Intent.IdempotencyKey) — an identity binding for the row. The pin is
-- looked up in 0013 by the CANONICAL PROVIDER OPERATION KEY
-- (providerOperationKey(intent)), the key the executor passed to Upload; the
-- two keys are different on purpose.
--
-- The table is APPEND-ONLY IN SQL: a trigger refuses UPDATE and DELETE
-- issued directly, independent of the repository, for any role other than
-- the table owner; it is NOT a guarantee against the schema owner, who can
-- disable the trigger. TRUNCATE is deliberately
-- NOT refused: it is an owner-only operation no production code path issues,
-- and the disposable-DB test harness (internal/dbtest) truncates every table
-- between tests — refusing it would break test isolation cleanup. The table
-- is therefore row-append-only; no repository path updates or deletes rows.
-- Rows are never updated or deleted; an identical re-record is an idempotent
-- no-op and a different digest for the same attempt fails closed.
--
-- size/file_length are ONE quantity (the digest covers exactly file_length
-- bytes); only file_length is stored. Legacy download/transfer reconcilers do
-- not query this table, so older binaries cannot mistake observed evidence
-- for a job. Additive only: no existing table or column is altered; the one
-- new object on an existing table is a UNIQUE index enabling the composite FK
-- that binds every journal row to (intent, owner) at the database level.
CREATE UNIQUE INDEX IF NOT EXISTS idx_publication_intents_id_owner
    ON publication_intents (id, owner_id);

CREATE FUNCTION publication_observed_digests_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'publication_observed_digests is append-only: % is refused', TG_OP;
END;
$$;

CREATE TABLE publication_observed_digests (
    intent_id TEXT NOT NULL,
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    destination_id TEXT NOT NULL CHECK (char_length(destination_id) > 0),
    idempotency_key TEXT NOT NULL CHECK (char_length(idempotency_key) > 0),
    drive_revision_id TEXT NOT NULL CHECK (char_length(drive_revision_id) > 0),
    info_hash TEXT NOT NULL CHECK (info_hash ~ '^[0-9a-f]{40}$'),
    file_index INT NOT NULL CHECK (file_index >= 0),
    file_offset BIGINT NOT NULL CHECK (file_offset >= 0),
    file_length BIGINT NOT NULL CHECK (file_length > 0),
    evidence_version INT NOT NULL CHECK (evidence_version = 1),
    digest_algorithm TEXT NOT NULL CHECK (digest_algorithm = 'sha256'),
    digest TEXT NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    attempt INT NOT NULL CHECK (attempt >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (intent_id, info_hash, file_index, attempt),
    -- The row belongs to the intent's owner: the composite FK plus the
    -- UNIQUE(id, owner_id) index above reject foreign-owner bindings in SQL,
    -- independently of the repository's checks under the lease.
    FOREIGN KEY (intent_id, owner_id)
        REFERENCES publication_intents (id, owner_id)
);

CREATE TRIGGER trg_publication_observed_digests_no_update_delete
    BEFORE UPDATE OR DELETE ON publication_observed_digests
    FOR EACH ROW EXECUTE FUNCTION publication_observed_digests_append_only();
