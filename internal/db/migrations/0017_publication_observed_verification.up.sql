-- OBSERVED-EVIDENCE VERIFICATION (torrent_v1_pieces), ADDITIVE + ONE
-- CONSTRAINT REPLACEMENT — fatia 3/3: the durable remote_created →
-- remote_verified transition for pieces intents.
--
-- publication_intents gains the OBSERVED_* columns: the journaled observed
-- digest (0015) that closed the intent, bound to the Drive revision the
-- upload journal (0013) pinned when the digest was journaled. All four are
-- NULL together or set together (parity CHECKs), only 'sha256' is accepted,
-- and a set observed digest is only legal on a remote_verified row —
-- RecordObservedVerification writes state and evidence in one leased
-- transaction, so no intermediate shape exists. Legacy rows backfill NULL
-- (nullable columns, no rewrite).
--
-- CHECKS REPLACED (the one non-additive step, announced by 0016): the 0012
-- closing CHECK demanded verification_digest = content_digest on EVERY
-- remote_verified row — impossible for pieces intents, whose content_digest
-- is the METAINFO digest, an admission artifact. That impossibility is why
-- 0016 had to add publication_intents_pieces_mode_open_check refusing
-- remote_verified on pieces intents outright. 0017 replaces BOTH with ONE
-- mode-conditional closing CHECK (publication_intents_close_check):
--
--   - manifest_sha256: exactly the legacy rule — the full read's digest must
--     equal the manifest digest, with the manifest's own algorithm.
--   - torrent_v1_pieces: the full read's digest must equal the OBSERVED
--     digest recorded on the row, with the observed digest's algorithm, and
--     the observed evidence must be bound to remote_version — and the
--     verification must carry the observed mode's OWN method,
--     observed_sha256_full_read_v1, so a manifest-rule close (the 0012
--     method) can never close a pieces intent even with a coincidentally
--     equal digest.
--
-- pieces_mode_open_check is dropped: its subject is now enforced by the
-- pieces branch of close_check (a pieces intent may reach remote_verified,
-- but ONLY with journaled observed evidence recorded on the row).
--
-- TRIGGER EXISTS (0015): CHECKs cannot run subqueries, so a BEFORE
-- UPDATE/INSERT trigger refuses to close a pieces intent as remote_verified
-- unless publication_observed_digests actually holds a row for the intent's
-- admitted origin (publication_intent_origins) whose digest, algorithm and
-- drive_revision_id are exactly the recorded observed evidence. The journal
-- is append-only and every row was lease-bound and revision-pinned at
-- Record time, so this makes remote_verified on a pieces intent provably
-- DERIVED FROM the journaled evidence — a writer outside the gated
-- repository (notably a pre-0017 binary, tolerated by internal/db/edge.go
-- against a newer schema) cannot invent an observed digest in SQL. Same
-- limit as 0015/0016: not a guarantee against the schema owner, who can
-- disable the trigger, and no production path closes intents outside the gated
-- repository.
--
-- evidence_mode stays immutable (0016's trigger is untouched). Legacy
-- download/transfer reconcilers do not query these objects, so older
-- binaries cannot mistake observed evidence for a job.
ALTER TABLE publication_intents
    ADD COLUMN observed_digest_algorithm TEXT,
    ADD COLUMN observed_digest TEXT,
    ADD COLUMN observed_drive_revision_id TEXT,
    ADD COLUMN observed_at TIMESTAMPTZ;

ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_observed_evidence_check CHECK (
        ((observed_digest IS NULL) = (observed_digest_algorithm IS NULL)) AND
        ((observed_digest IS NULL) = (observed_drive_revision_id IS NULL)) AND
        ((observed_digest IS NULL) = (observed_at IS NULL)) AND
        ((observed_digest IS NULL) OR
            (observed_digest_algorithm = 'sha256' AND
             observed_digest ~ '^[0-9a-f]{64}$' AND
             char_length(observed_drive_revision_id) > 0)) AND
        ((observed_digest IS NULL) OR state = 'remote_verified')
    );

-- Replace the 0012 closing CHECK. It is unnamed (a generated table
-- constraint), so it is located by its definition — the only CHECK on this
-- table that closes remote_verified against content_digest — and refused
-- unless found exactly once, so the migration fails closed on an unexpected
-- schema instead of silently keeping or dropping the wrong constraint.
DO $$
DECLARE
    legacy TEXT;
    matches INT;
BEGIN
    SELECT count(*) INTO matches FROM pg_constraint
    WHERE conrelid = 'publication_intents'::regclass AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%verification_digest = content_digest%';
    IF matches <> 1 THEN
        RAISE EXCEPTION '0017: expected exactly one legacy closing CHECK on publication_intents, found %', matches;
    END IF;
    SELECT conname INTO legacy FROM pg_constraint
    WHERE conrelid = 'publication_intents'::regclass AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%verification_digest = content_digest%';
    EXECUTE format('ALTER TABLE publication_intents DROP CONSTRAINT %I', legacy);
END;
$$;

ALTER TABLE publication_intents DROP CONSTRAINT IF EXISTS publication_intents_pieces_mode_open_check;

ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_close_check CHECK (
        (state <> 'remote_verified') OR
        (remote_version IS NOT NULL AND
         verification_method IS NOT NULL AND
         verification_algorithm IS NOT NULL AND verified_at IS NOT NULL AND
         (
             (evidence_mode = 'manifest_sha256' AND
              verification_method = 'exact_version_full_read' AND
              verification_algorithm = content_digest_algorithm AND
              verification_digest IS NOT NULL AND verification_digest = content_digest) OR
             (evidence_mode = 'torrent_v1_pieces' AND
              verification_method = 'observed_sha256_full_read_v1' AND
              observed_digest IS NOT NULL AND observed_digest_algorithm IS NOT NULL AND
              observed_drive_revision_id IS NOT NULL AND observed_drive_revision_id = remote_version AND
              verification_algorithm = observed_digest_algorithm AND
              verification_digest IS NOT NULL AND verification_digest = observed_digest)
         )
        )
    );

CREATE FUNCTION publication_intents_pieces_verified_journal() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state = 'remote_verified' AND NEW.evidence_mode = 'torrent_v1_pieces' THEN
        IF NEW.observed_digest IS NULL OR NEW.observed_digest_algorithm IS NULL OR NEW.observed_drive_revision_id IS NULL THEN
            RAISE EXCEPTION 'remote_verified on a torrent_v1_pieces intent requires the observed evidence recorded on the row';
        END IF;
        IF NEW.remote_version IS NULL OR NEW.observed_drive_revision_id <> NEW.remote_version THEN
            RAISE EXCEPTION 'the observed evidence must be bound to the pinned remote version';
        END IF;
        IF NOT EXISTS (
            SELECT 1
            FROM publication_observed_digests d
            JOIN publication_intent_origins o
              ON o.intent_id = d.intent_id AND o.owner_id = d.owner_id
            WHERE d.intent_id = NEW.id
              AND d.info_hash = o.info_hash
              AND d.file_index = o.file_index
              AND d.file_offset = o.file_offset
              AND d.file_length = o.file_length
              AND d.digest_algorithm = NEW.observed_digest_algorithm
              AND d.digest = NEW.observed_digest
              AND d.drive_revision_id = NEW.observed_drive_revision_id
        ) THEN
            RAISE EXCEPTION 'remote_verified on a torrent_v1_pieces intent requires a journaled observed digest (0015) bound to the pinned revision';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_publication_intents_pieces_verified_journal
    BEFORE UPDATE OR INSERT ON publication_intents
    FOR EACH ROW EXECUTE FUNCTION publication_intents_pieces_verified_journal();

-- VISIBILITY: 0012's CHECK allows only the manifest method on a 'visible'
-- observation. The observed mode closes with its OWN method, so the CHECK is
-- widened to both, and a trigger branches by the INTENT's evidence mode: a
-- pieces intent accepts only observed_sha256_full_read_v1, a manifest intent
-- only exact_version_full_read — the same per-mode rule RecordVisibility
-- enforces, again independently of the repository. (The CHECK cannot branch
-- by mode itself: publication_visibility carries no evidence_mode column.)
DO $$
DECLARE
    legacy TEXT;
    matches INT;
BEGIN
    SELECT count(*) INTO matches FROM pg_constraint
    WHERE conrelid = 'publication_visibility'::regclass AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%evidence_method = %exact_version_full_read%';
    IF matches <> 1 THEN
        RAISE EXCEPTION '0017: expected exactly one visibility method CHECK on publication_visibility, found %', matches;
    END IF;
    SELECT conname INTO legacy FROM pg_constraint
    WHERE conrelid = 'publication_visibility'::regclass AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%evidence_method = %exact_version_full_read%';
    EXECUTE format('ALTER TABLE publication_visibility DROP CONSTRAINT %I', legacy);
END;
$$;

ALTER TABLE publication_visibility
    ADD CONSTRAINT publication_visibility_visible_method_check CHECK (
        (status <> 'visible') OR
        (remote_account_id IS NOT NULL AND char_length(remote_account_id) > 0 AND remote_object_id IS NOT NULL AND char_length(remote_object_id) > 0 AND
         remote_version IS NOT NULL AND char_length(remote_version) > 0 AND
         evidence_method IN ('exact_version_full_read', 'observed_sha256_full_read_v1') AND
         evidence_algorithm IS NOT NULL AND evidence_algorithm IN ('md5','sha1','sha256') AND evidence_digest IS NOT NULL));

CREATE FUNCTION publication_visibility_mode_method() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    intent_mode TEXT;
BEGIN
    IF NEW.status = 'visible' THEN
        SELECT evidence_mode INTO intent_mode FROM publication_intents WHERE id = NEW.intent_id;
        IF intent_mode = 'torrent_v1_pieces' AND NEW.evidence_method IS DISTINCT FROM 'observed_sha256_full_read_v1' THEN
            RAISE EXCEPTION 'a visible observation of a torrent_v1_pieces intent must carry observed_sha256_full_read_v1';
        END IF;
        IF intent_mode = 'manifest_sha256' AND NEW.evidence_method IS DISTINCT FROM 'exact_version_full_read' THEN
            RAISE EXCEPTION 'a visible observation of a manifest_sha256 intent must carry exact_version_full_read';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_publication_visibility_mode_method
    BEFORE INSERT OR UPDATE ON publication_visibility
    FOR EACH ROW EXECUTE FUNCTION publication_visibility_mode_method();
