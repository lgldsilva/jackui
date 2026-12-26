-- TVs (DLNA renderers) JackUI may play on, registered by an administrator,
-- and the users who may use each one (administrators may use all). host is the
-- IPv4 address of location and is what identifies a TV: two boxes of the same
-- model may announce the same udn. (ADDITIVE: older binaries ignore both.)
CREATE TABLE IF NOT EXISTS cast_devices (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT        NOT NULL CHECK (name <> ''),
    location   TEXT        NOT NULL,
    host       TEXT        NOT NULL UNIQUE,
    udn        TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS cast_device_grants (
    device_id BIGINT NOT NULL REFERENCES cast_devices (id) ON DELETE CASCADE,
    user_id   BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (device_id, user_id)
);
