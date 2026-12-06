-- The unproven head of a lost-acknowledgement recovery (ADDITIVE).
--
-- When Drive completed an upload but its revision never reached this
-- journal, the adapter uploads the body again as a new revision through an
-- update session. The head the file had before that update is the unproven
-- revision: it is journaled with the update session so a completion naming
-- it is refused on every later attempt that resumes the session, not only in
-- the call that opened it. Saves never erase it (an empty value keeps it).
ALTER TABLE publication_drive_uploads
    ADD COLUMN unproven_head_id TEXT NOT NULL DEFAULT '';
