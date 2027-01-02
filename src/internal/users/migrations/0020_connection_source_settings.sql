-- +goose Up
ALTER TABLE user_connections ADD COLUMN source_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE user_connections ADD COLUMN remote_user_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE user_connections DROP COLUMN remote_user_id;
ALTER TABLE user_connections DROP COLUMN source_mode;
