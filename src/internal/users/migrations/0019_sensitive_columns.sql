-- +goose Up
-- Consumers such as debug SQL must exclude sensitive columns. Add metadata in
-- the same migration whenever a new column may contain a credential or secret.
CREATE TABLE sensitive_columns (
    table_name TEXT NOT NULL,
    column_name TEXT NOT NULL,
    PRIMARY KEY (table_name, column_name)
);
INSERT INTO sensitive_columns (table_name, column_name) VALUES
    ('users', 'password_hash'),
    ('users', 'bookmark_token_hash'),
    ('users', 'reset_token_hash'),
    ('users', 'invite_token_hash'),
    ('smtp_settings', 'password'),
    ('integration_settings', 'hardcover_token'),
    ('integration_settings', 'chaptarr_api_key'),
    ('bootstrap_settings', '*'),
    ('user_connections', 'secret'),
    ('user_connections', 'last_error');

-- +goose Down
DROP TABLE sensitive_columns;
