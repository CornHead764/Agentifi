-- +goose Up
CREATE TABLE odometer_feeds (
    account_id TEXT NOT NULL PRIMARY KEY,
    household_id TEXT NOT NULL REFERENCES households(id) ON DELETE CASCADE,
    token_hash BLOB NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    last_used_at INTEGER
) STRICT;

-- +goose Down
DROP TABLE odometer_feeds;
