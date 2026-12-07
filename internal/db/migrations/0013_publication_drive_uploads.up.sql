-- Per-intent provider state needed to safely resume Google Drive uploads.
-- Resumable session URLs are encrypted by publicationdrive.SQLStateStore, whose
-- associated data also covers the physical folder binding below.
-- drive_folder_id/drive_id bind the pre-generated file id to the physical
-- Drive folder resolved when the session was opened; a later remap of the
-- logical destination is rejected before any byte is sent. revision_id is the
-- revision Drive reported for the bytes this journal created (captured from the
-- upload response); recovery without it is treated as inconclusive.
CREATE TABLE publication_drive_uploads (
    account_id TEXT NOT NULL CHECK (char_length(account_id) > 0),
    destination_id TEXT NOT NULL CHECK (char_length(destination_id) > 0),
    idempotency_key TEXT NOT NULL CHECK (char_length(idempotency_key) > 0),
    drive_file_id TEXT NOT NULL CHECK (char_length(drive_file_id) > 0),
    drive_folder_id TEXT NOT NULL CHECK (char_length(drive_folder_id) > 0),
    drive_id TEXT NOT NULL DEFAULT '',
    revision_id TEXT NOT NULL DEFAULT '',
    fencing_token BIGINT NOT NULL DEFAULT 0 CHECK (fencing_token >= 0),
    resumable_session_ciphertext TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, destination_id, idempotency_key)
);
