-- Resume checkpoints of torrent_v1_pieces upload passes (#350): the SHA-256
-- state (crypto/sha256's encoding.BinaryMarshaler form, 108 bytes) over the
-- first byte_offset bytes of one admitted file, so a retried upload resumes
-- at the provider's acknowledged offset instead of re-reading (for a swarm
-- source: re-downloading) the whole prefix. Keyed by the ORIGIN identity
-- (infohash, file index, offset, length), not by intent: the state is a
-- function of the file's content alone, so any pass over the same origin may
-- use it. It is a cache, not evidence: the observed digest it seeds is still
-- held to a full readback of the exact remote revision before an intent
-- closes. Additive and isolated: no existing table is touched.
--
-- Takes 0030: the open draft PR #367 (encrypted mounts) must renumber its
-- 0030-0034 after it, or golang-migrate would skip them on a database
-- already past them.
CREATE TABLE publication_resume_checkpoints (
    info_hash TEXT NOT NULL CHECK (info_hash ~ '^[0-9a-f]{40}$'),
    file_index INT NOT NULL CHECK (file_index >= 0),
    file_offset BIGINT NOT NULL CHECK (file_offset >= 0),
    file_length BIGINT NOT NULL CHECK (file_length > 0),
    byte_offset BIGINT NOT NULL CHECK (byte_offset > 0 AND byte_offset < file_length),
    sha256_state BYTEA NOT NULL CHECK (octet_length(sha256_state) = 108),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (info_hash, file_index, file_offset, file_length, byte_offset)
);
