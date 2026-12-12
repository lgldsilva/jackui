-- Reverts 0035. Held/started items become failed (their files are already
-- in _done/: moving them back into the alias folder adds them again).
ALTER TABLE downloads DROP COLUMN IF EXISTS seed_after;
DROP INDEX IF EXISTS watch_folder_items_waiting_idx;
UPDATE watch_folder_items SET state = 'failed', reason = 'discarded' WHERE state IN ('held', 'start');
ALTER TABLE watch_folder_items DROP COLUMN IF EXISTS seed;
ALTER TABLE watch_folder_items DROP COLUMN IF EXISTS hold;
ALTER TABLE watch_folder_items DROP COLUMN IF EXISTS magnet;
ALTER TABLE watch_folder_items DROP CONSTRAINT IF EXISTS watch_folder_items_state_check;
ALTER TABLE watch_folder_items ADD CONSTRAINT watch_folder_items_state_check
    CHECK (state IN ('claimed', 'added', 'duplicate', 'failed'));
