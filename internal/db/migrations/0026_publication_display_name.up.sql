-- The name the provider gives the published object (the file's own name in
-- the torrent). '' keeps the provider's default (the operation key), which
-- is what every intent written before this column got. One path component:
-- no separator, no C0/C1 control character (explicit ranges: [[:cntrl:]]
-- depends on the server's locale and would refuse names Go accepts), never
-- "." or "..".
ALTER TABLE publication_intents
    ADD COLUMN IF NOT EXISTS display_name TEXT NOT NULL DEFAULT ''
    CHECK (char_length(display_name) <= 1024
           AND position('/' in display_name) = 0
           AND display_name !~ '[\x01-\x1f\x7f-\x9f]'
           AND display_name NOT IN ('.', '..'));
