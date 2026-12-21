-- +goose Up
ALTER TABLE odometer_feeds ADD COLUMN rejected_value TEXT;
ALTER TABLE odometer_feeds ADD COLUMN rejected_unit TEXT;
ALTER TABLE odometer_feeds ADD COLUMN rejected_reason TEXT;
ALTER TABLE odometer_feeds ADD COLUMN rejected_at INTEGER;

-- +goose Down
ALTER TABLE odometer_feeds DROP COLUMN rejected_at;
ALTER TABLE odometer_feeds DROP COLUMN rejected_reason;
ALTER TABLE odometer_feeds DROP COLUMN rejected_unit;
ALTER TABLE odometer_feeds DROP COLUMN rejected_value;
