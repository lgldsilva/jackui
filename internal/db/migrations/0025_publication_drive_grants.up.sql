-- Who may publish to a logical Drive destination: one row per (user,
-- destination). publicationdrive's SQLAuthorizer requires a row here, an
-- active user of role user or admin (guest and the anonymous user 0 never
-- publish) and an enabled destination. Deleting the user or the destination
-- removes its grants. Rows are managed by an operator.
CREATE TABLE IF NOT EXISTS publication_drive_grants (
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    account_id TEXT   NOT NULL,
    logical_id TEXT   NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, account_id, logical_id),
    FOREIGN KEY (account_id, logical_id)
        REFERENCES publication_drive_destinations (account_id, logical_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS publication_drive_grants_destination
    ON publication_drive_grants (account_id, logical_id);
