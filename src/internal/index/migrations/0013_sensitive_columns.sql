-- +goose Up
-- Consumers such as debug SQL must exclude sensitive columns. Add metadata in
-- the same migration whenever a new column may contain a credential or secret.
CREATE TABLE sensitive_columns (
    table_name TEXT NOT NULL,
    column_name TEXT NOT NULL,
    PRIMARY KEY (table_name, column_name)
);
INSERT INTO sensitive_columns (table_name, column_name) VALUES
    ('books', 'description'),
    ('books', 'parse_error'),
    ('book_enrichment', 'description'),
    ('chaptarr_catalog_cache', 'books_json'),
    ('meta', '*');

-- +goose Down
DROP TABLE sensitive_columns;
