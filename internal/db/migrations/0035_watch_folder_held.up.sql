-- Watch folder phase 2 (#392). ADDITIVE.
--
-- watch_folder_items: a Drive drop under _paused/_review is HELD (state
-- 'held') until its owner starts it from Downloads ('start': the primary's
-- scanner runs it, then records the outcome) or discards it ('failed',
-- reason 'discarded'). magnet is what the run publishes (infohash, name and
-- trackers on public hosts only); hold says why it waits; seed asks to keep
-- seeding from Drive once published (_seed).
--
-- downloads.seed_after: a local _seed drop keeps seeding once completed
-- (like a seed-tracker torrent), until the user stops it. Older binaries
-- ignore it (they only lose the extra seeding).
ALTER TABLE watch_folder_items DROP CONSTRAINT IF EXISTS watch_folder_items_state_check;
ALTER TABLE watch_folder_items ADD CONSTRAINT watch_folder_items_state_check
    CHECK (state IN ('claimed', 'added', 'duplicate', 'failed', 'held', 'start'));
ALTER TABLE watch_folder_items ADD COLUMN IF NOT EXISTS magnet TEXT NOT NULL DEFAULT ''
    CHECK (char_length(magnet) <= 16384);
ALTER TABLE watch_folder_items ADD COLUMN IF NOT EXISTS hold TEXT NOT NULL DEFAULT ''
    CHECK (hold IN ('', 'paused', 'review'));
ALTER TABLE watch_folder_items ADD COLUMN IF NOT EXISTS seed BOOLEAN NOT NULL DEFAULT false;
-- The held list (owner's Downloads page) and the scanner's start queue.
CREATE INDEX IF NOT EXISTS watch_folder_items_waiting_idx
    ON watch_folder_items (owner_id, state) WHERE state IN ('held', 'start');

ALTER TABLE downloads ADD COLUMN IF NOT EXISTS seed_after BOOLEAN NOT NULL DEFAULT false;
