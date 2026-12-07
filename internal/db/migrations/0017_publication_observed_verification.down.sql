-- Removes exactly the objects 0017 created. INTERRUPTION NOTE: after a
-- down→up cycle (or a down over a database that already used 0017), the
-- guards 0016 restored refuse torrent_v1_pieces intents at remote_verified
-- (pieces_mode_open_check) and the restored manifest closing CHECK demands
-- verification_digest = content_digest. A pieces intent that ALREADY closed
-- as remote_verified under 0017 carries observed evidence whose digest is
-- NOT content_digest, so ADD CONSTRAINT fails on it — the down must run
-- only while no pieces intent is remote_verified (that journal state is the
-- accepted interruption of rolling 0017 back: the ORIGIN rows and the 0015
-- observed digests survive, so re-run 0015's journal queries before rolling
-- back production). The observed_* columns are dropped with their evidence.
-- ATOMICITY NOTE: this file has no explicit BEGIN/COMMIT - it is atomic only
-- because the migration runner (golang-migrate via pgx) sends the whole file
-- as ONE simple query, which PostgreSQL wraps in a single implicit
-- transaction. A manual downgrade (e.g. psql without ON_ERROR_STOP / single
-- transaction) can leave partial state: some objects dropped, the restored
-- CHECKs not applied. Always downgrade through the runner.
DROP TRIGGER IF EXISTS trg_publication_intents_pieces_verified_journal ON publication_intents;
DROP FUNCTION IF EXISTS publication_intents_pieces_verified_journal();

-- Restores the 0016 guards: the mode-conditional close_check is replaced by
-- the legacy manifest-only closing rule (0012's expression, named here for
-- 0017's up to find and replace again on a later up) plus the outright
-- refusal of remote_verified on pieces intents.
ALTER TABLE publication_intents DROP CONSTRAINT IF EXISTS publication_intents_close_check;
ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_manifest_close_check CHECK (
        (state <> 'remote_verified') OR
        (remote_version IS NOT NULL AND
         verification_method IS NOT NULL AND verification_method = 'exact_version_full_read' AND
         verification_algorithm IS NOT NULL AND verification_algorithm = content_digest_algorithm AND
         verification_digest IS NOT NULL AND verification_digest = content_digest AND
         verified_at IS NOT NULL)
    );
ALTER TABLE publication_intents
    ADD CONSTRAINT publication_intents_pieces_mode_open_check
    CHECK (evidence_mode <> 'torrent_v1_pieces' OR state <> 'remote_verified');

ALTER TABLE publication_intents
    DROP COLUMN IF EXISTS observed_at,
    DROP COLUMN IF EXISTS observed_drive_revision_id,
    DROP COLUMN IF EXISTS observed_digest,
    DROP COLUMN IF EXISTS observed_digest_algorithm;

-- Visibility: restores exactly the 0012 CHECK the up replaced (located by
-- definition on the up as well), and removes the mode-method trigger.
DROP TRIGGER IF EXISTS trg_publication_visibility_mode_method ON publication_visibility;
DROP FUNCTION IF EXISTS publication_visibility_mode_method();
DO $$
DECLARE
    widened TEXT;
    matches INT;
BEGIN
    SELECT count(*) INTO matches FROM pg_constraint
    WHERE conrelid = 'publication_visibility'::regclass AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%observed_sha256_full_read_v1%';
    IF matches <> 1 THEN
        RAISE EXCEPTION '0017 down: expected exactly one widened visibility method CHECK, found %', matches;
    END IF;
    SELECT conname INTO widened FROM pg_constraint
    WHERE conrelid = 'publication_visibility'::regclass AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%observed_sha256_full_read_v1%';
    EXECUTE format('ALTER TABLE publication_visibility DROP CONSTRAINT %I', widened);
END;
$$;

ALTER TABLE publication_visibility
    ADD CONSTRAINT publication_visibility_visible_method_check CHECK (
        (status <> 'visible') OR
        (remote_account_id IS NOT NULL AND char_length(remote_account_id) > 0 AND remote_object_id IS NOT NULL AND char_length(remote_object_id) > 0 AND
         remote_version IS NOT NULL AND char_length(remote_version) > 0 AND evidence_method = 'exact_version_full_read' AND
         evidence_algorithm IS NOT NULL AND evidence_algorithm IN ('md5','sha1','sha256') AND evidence_digest IS NOT NULL));
