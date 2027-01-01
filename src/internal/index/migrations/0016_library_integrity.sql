-- +goose Up
CREATE TABLE library_recovery (
    table_name TEXT NOT NULL,
    original_book_id INTEGER NOT NULL,
    record_json TEXT NOT NULL,
    recovered_book_id INTEGER,
    UNIQUE(table_name, original_book_id, record_json)
);
-- Recovery records contain complete historical rows, including excluded fields.
INSERT INTO sensitive_columns (table_name, column_name) VALUES ('library_recovery', '*');

ALTER TABLE book_enrichment ADD COLUMN hardcover_verified INTEGER NOT NULL DEFAULT 0;
ALTER TABLE book_enrichment ADD COLUMN hardcover_check_after INTEGER NOT NULL DEFAULT 0;
ALTER TABLE book_enrichment ADD COLUMN hardcover_check_attempts INTEGER NOT NULL DEFAULT 0;

-- +goose Down
-- Historical recovery evidence is deliberately retained on downgrade.
