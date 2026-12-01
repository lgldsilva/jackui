-- Composite partial indexes for non-incognito search history queries:
-- ListQueries filters by (user_id, incognito = 0) and orders by MAX(saved_at) DESC;
-- Search filters by (user_id, incognito = 0, LOWER(query)).
CREATE INDEX IF NOT EXISTS idx_results_user_saved
    ON results(user_id, saved_at DESC)
    WHERE incognito = 0;

CREATE INDEX IF NOT EXISTS idx_results_user_query
    ON results(user_id, LOWER(query))
    WHERE incognito = 0;
