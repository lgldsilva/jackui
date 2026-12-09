-- Background jobs (migration of a plaintext library, scope-key rotation), one
-- per kind per scope. ownership reuses the node-lease pattern: owner_instance +
-- lease_until keep exactly one runner, and cursor/progress make the job
-- resumable across restarts.
CREATE TABLE IF NOT EXISTS atrest_jobs (
    id             TEXT   PRIMARY KEY,
    kind           TEXT   NOT NULL CHECK (kind IN ('migration', 'rotation')),
    scope_id       TEXT   NOT NULL REFERENCES atrest_scopes (id) ON DELETE CASCADE,
    state          TEXT   NOT NULL CHECK (state IN ('idle', 'running', 'paused', 'completed', 'failed')),
    cursor_path    TEXT,
    files_total    BIGINT NOT NULL DEFAULT 0,
    files_done     BIGINT NOT NULL DEFAULT 0,
    bytes_total    BIGINT NOT NULL DEFAULT 0,
    bytes_done     BIGINT NOT NULL DEFAULT 0,
    last_error     TEXT,
    owner_instance TEXT,
    lease_until    TIMESTAMPTZ,
    started_at     TIMESTAMPTZ,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (kind, scope_id)
);
