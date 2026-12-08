-- Removes exactly the objects 0016 created. INTERRUPTION NOTE: after a
-- down→up cycle every torrent_v1_pieces intent is re-created as
-- manifest_sha256 with ContentDigest still holding the METAINFO digest (the
-- column's constant backfill); the manifest rule cannot VERIFY such an
-- intent, and the executor/gates will fail it closed. That journal
-- reclassification is the accepted interruption of rolling 0016 back: the
-- intents' ORIGINS DO NOT survive the down (this script drops the
-- publication_intent_origins table, and a later up re-creates it empty);
-- only the 0015 observed digests survive. Re-run 0015's journal queries
-- before rolling back production.
DROP TABLE IF EXISTS publication_intent_origins;
DROP TRIGGER IF EXISTS trg_publication_intents_evidence_mode_immutable ON publication_intents;
DROP FUNCTION IF EXISTS publication_intents_evidence_mode_immutable();
ALTER TABLE publication_intents DROP CONSTRAINT IF EXISTS publication_intents_pieces_mode_open_check;
ALTER TABLE publication_intents DROP CONSTRAINT IF EXISTS publication_intents_evidence_mode_check;
ALTER TABLE publication_intents DROP COLUMN IF EXISTS evidence_mode;
