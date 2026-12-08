-- The name the provider gives the published object (the file's own name in
-- the torrent). '' keeps the provider's default (the operation key), which
-- is what every intent written before this column got. One path component:
-- no separator, no control character, never "." or "..".
ALTER TABLE publication_intents
    ADD COLUMN IF NOT EXISTS display_name TEXT NOT NULL DEFAULT ''
    CHECK (char_length(display_name) <= 1024
           AND position('/' in display_name) = 0
           AND display_name !~ '[[:cntrl:]]'
           AND display_name NOT IN ('.', '..'));
