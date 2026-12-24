-- +goose Up
ALTER TABLE book_enrichment ADD COLUMN author_from_title_repair INTEGER NOT NULL DEFAULT 0;

-- Revisit path-matched books whose author starts with part of the provider
-- title. The enrichment logic performs a stricter check before replacing it.
UPDATE book_enrichment SET status = ''
WHERE status = 'done' AND source = 'chaptarr' AND LENGTH(TRIM(title)) >= 7
  AND book_id IN (
    SELECT id FROM books WHERE INSTR(LOWER(author), LOWER(SUBSTR(TRIM(book_enrichment.title), 1, 7))) > 0
  );

-- +goose Down
ALTER TABLE book_enrichment DROP COLUMN author_from_title_repair;
