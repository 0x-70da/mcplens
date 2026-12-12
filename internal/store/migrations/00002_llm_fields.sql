-- +goose Up
ALTER TABLE events ADD COLUMN provider TEXT;
ALTER TABLE events ADD COLUMN model TEXT;
ALTER TABLE events ADD COLUMN status_code INTEGER;
ALTER TABLE events ADD COLUMN usage_json TEXT;

-- +goose Down
ALTER TABLE events DROP COLUMN usage_json;
ALTER TABLE events DROP COLUMN status_code;
ALTER TABLE events DROP COLUMN model;
ALTER TABLE events DROP COLUMN provider;
