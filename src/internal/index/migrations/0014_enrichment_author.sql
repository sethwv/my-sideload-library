-- +goose Up
ALTER TABLE book_enrichment ADD COLUMN author TEXT;
ALTER TABLE book_enrichment ADD COLUMN sort_author TEXT;

-- Revisit successful automatic matches whose EPUB author is missing.
UPDATE book_enrichment SET status = ''
WHERE status = 'done' AND source IN ('chaptarr', 'hardcover')
  AND book_id IN (SELECT id FROM books WHERE LOWER(TRIM(COALESCE(author, ''))) IN ('', 'unknown'));

-- +goose Down
ALTER TABLE book_enrichment DROP COLUMN sort_author;
ALTER TABLE book_enrichment DROP COLUMN author;
