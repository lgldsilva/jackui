-- publicationdrive.SQLStateStore.DestinationForFile resolves a Drive file id back
-- to its logical destination on every metadata lookup and exact-version read.
-- UNIQUE: one Drive file id belongs to exactly one (account, destination, key)
-- journal row, so the reverse lookup can never be ambiguous; without the index
-- the probe is a sequential scan over the upload journal.
CREATE UNIQUE INDEX IF NOT EXISTS publication_drive_uploads_account_file_idx
    ON publication_drive_uploads (account_id, drive_file_id);
