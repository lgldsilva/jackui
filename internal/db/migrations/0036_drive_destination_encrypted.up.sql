-- encrypted: uploads to this destination are written in rclone's crypt
-- format (contents and names), readable through an rclone crypt remote over
-- the destination folder with the node's JACKUI_PUBLICATION_CRYPT_PASSWORD/SALT.
-- Fixed at creation, like folder_id: flipping it would mix plain and
-- encrypted objects in one folder.
ALTER TABLE publication_drive_destinations
    ADD COLUMN IF NOT EXISTS encrypted BOOLEAN NOT NULL DEFAULT false;
