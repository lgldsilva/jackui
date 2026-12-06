-- Evidence mode + admitted origin (ADDITIVE and ISOLATED).
--
-- evidence_mode records WHICH evidence a publication is held to, using the
-- modes already defined in internal/publicationintent/observed.go:
--
--   - manifest_sha256: a digest from a trusted manifest independent of the
--     source (Intent.ContentDigest). The only mode that existed before this
--     migration, so every legacy row backfills to it: the column is added
--     NOT NULL with that constant default, which PostgreSQL 11+ applies as
--     metadata only (no table rewrite, no long lock).
--   - torrent_v1_pieces: the source has NO prior digest; the approved v1
--     metainfo is the only evidence about the source and the SHA-256 is
--     OBSERVED over the bytes of one complete pass (0015's journal records
--     those passes).
--
-- publication_intent_origins persists the OriginIdentity of a
-- torrent_v1_pieces intent BEFORE any I/O: the approved infohash, the
-- file's index in the metainfo, its offset in the concatenation of the
-- torrent's files and its declared length. One row per intent (an intent is
-- one file): the PRIMARY KEY makes a second origin impossible, and the
-- composite FK plus the UNIQUE(id, owner_id) index from 0015 bind the row to
-- the intent's owner at the database level, so a foreign-owner origin is
-- rejected in SQL, independently of the repository.
--
-- WHAT THE SCHEMA ENFORCES ABOUT THE MODE: until the observed-evidence
-- transition exists (added by 0017), a torrent_v1_pieces intent CANNOT reach
-- remote_verified — the 0012 closing CHECK only demands
-- verification_digest = content_digest, and in pieces mode content_digest is
-- the METAINFO digest, so without this guard any writer outside the gated
-- repository (notably a pre-0016 binary, tolerated by internal/db/edge.go
-- against a newer schema) could close a pieces intent under the manifest
-- rule. The CHECK below refuses exactly that; slice 3/3 must REPLACE it with
-- a CHECK demanding the observed evidence. evidence_mode itself is
-- immutable in SQL: a BEFORE UPDATE trigger refuses any reclassification
-- (the same append-only trigger pattern as 0015). BOTH guards have the same
-- limit as 0015 — they are not a guarantee against the schema owner, who can
-- disable the trigger or drop the CHECK (no production path updates
-- evidence_mode or closes intents outside the gated repository).
-- Legacy download/transfer reconcilers do not query these objects, so older
-- binaries cannot mistake evidence modes for jobs. Additive only: no
-- existing column is altered or removed.
ALTER TABLE publication_intents
    ADD COLUMN evidence_mode TEXT NOT NULL DEFAULT 'manifest_sha256';

ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_evidence_mode_check
    CHECK (evidence_mode IN ('manifest_sha256', 'torrent_v1_pieces'));

-- Until the observed-evidence transition exists (0017), pieces
-- intents stay open: remote_verified is refused IN SQL. Slice 3/3 REPLACES
-- this CHECK with one that demands the journaled observed evidence.
ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_pieces_mode_open_check
    CHECK (evidence_mode <> 'torrent_v1_pieces' OR state <> 'remote_verified');

-- evidence_mode is immutable in SQL: no UPDATE may reclassify an intent
-- into or out of a mode, because each mode's closing rule lives in a
-- different CHECK and a flip would dodge them. Owner-only escape hatch, as
-- in 0015: TRUNCATE is untouched and the schema owner can disable the
-- trigger; no production path updates evidence_mode.
CREATE FUNCTION publication_intents_evidence_mode_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.evidence_mode IS DISTINCT FROM OLD.evidence_mode THEN
        RAISE EXCEPTION 'publication_intents.evidence_mode is immutable: reclassification is refused';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_publication_intents_evidence_mode_immutable
    BEFORE UPDATE ON publication_intents
    FOR EACH ROW EXECUTE FUNCTION publication_intents_evidence_mode_immutable();

CREATE TABLE publication_intent_origins (
    -- owner_id is NOT NULL and is bound to the intent's owner by the composite
    -- FK; no owner_id > 0 floor here, because publication_intents itself
    -- admits owner 0 (the anonymous sentinel) and the origin must accept
    -- exactly the owners its intent can have.
    intent_id TEXT NOT NULL,
    owner_id BIGINT NOT NULL,
    info_hash TEXT NOT NULL CHECK (info_hash ~ '^[0-9a-f]{40}$'),
    file_index INT NOT NULL CHECK (file_index >= 0),
    file_offset BIGINT NOT NULL CHECK (file_offset >= 0),
    file_length BIGINT NOT NULL CHECK (file_length > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (intent_id),
    FOREIGN KEY (intent_id, owner_id)
        REFERENCES publication_intents (id, owner_id)
);
