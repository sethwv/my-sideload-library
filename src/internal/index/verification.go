package index

import (
	"database/sql"
	"fmt"
	"strconv"
)

type HardcoverVerification struct {
	BookID      int64
	HardcoverID string
	Source      string
}

// BooksNeedingHardcoverVerification includes completed Chaptarr records: the
// normal missing-metadata queue deliberately cannot revisit these.
func (d *DB) BooksNeedingHardcoverVerification(limit int) ([]HardcoverVerification, error) {
	rows, err := d.sql.Query(`SELECT book_id, COALESCE(hardcover_id, ''), source FROM book_enrichment be
		JOIN books b ON b.id = be.book_id
		WHERE source IN ('chaptarr', 'hardcover') AND status = 'done'
		  AND (COALESCE(hardcover_id, '') != '' OR (source = 'chaptarr' AND hardcover_status IN ('no_match', 'error')))
		  AND hardcover_verified = 0
		  AND hardcover_check_after >= 0 AND hardcover_check_after <= strftime('%s','now')
		ORDER BY book_id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []HardcoverVerification
	for rows.Next() {
		var c HardcoverVerification
		if err := rows.Scan(&c.BookID, &c.HardcoverID, &c.Source); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

// ConfirmHardcoverMatch is reserved for a successful provider response. Merely
// storing an ID supplied by another integration does not verify it.
func (d *DB) ConfirmHardcoverMatch(bookID int64, id string) error {
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 {
		return fmt.Errorf("invalid Hardcover ID %q", id)
	}
	_, err := d.sql.Exec(`UPDATE book_enrichment SET hardcover_id = ?, hardcover_verified = 1,
		hardcover_status = 'done', hardcover_check_after = 0, hardcover_check_attempts = 0
		WHERE book_id = ? AND source IN ('chaptarr', 'hardcover')`, id, bookID)
	return err
}

// FailHardcoverVerification bounds retries independently of the main queue.
// An unavailable/invalid ID is terminal; transient outages use capped backoff.
func (d *DB) FailHardcoverVerification(bookID int64, terminal bool) error {
	_, err := d.sql.Exec(`UPDATE book_enrichment SET
		hardcover_check_attempts = hardcover_check_attempts + 1,
		hardcover_check_after = CASE WHEN ? OR hardcover_check_attempts >= 4 THEN -1
			ELSE strftime('%s','now') + MIN(3600, 60 * (1 << MIN(6, hardcover_check_attempts))) END,
		hardcover_status = CASE WHEN ? THEN 'no_match' ELSE 'error' END
		WHERE book_id = ? AND source IN ('chaptarr', 'hardcover')`, terminal, terminal, bookID)
	return err
}

// ApplyVerifiedMetadata keeps Chaptarr's title/series authoritative during a
// verification-only lookup. It fills other blanks and reconciles provider status.
func (d *DB) ApplyVerifiedMetadata(bookID int64, id string, patch MetadataPatch) error {
	return d.withTx(func(tx *sql.Tx) error {
		var source string
		if err := tx.QueryRow(`SELECT source FROM book_enrichment WHERE book_id = ? AND hardcover_id = ?`, bookID, id).Scan(&source); err != nil {
			return err
		}
		if source != SourceChaptarr && source != SourceHardcover {
			return nil // A concurrent manual edit always wins.
		}
		cur, err := currentEnrichmentMerged(tx, bookID)
		if err != nil {
			return err
		}
		patch.Title = ""
		patch.Author = ""
		if cur.Series != "" {
			patch.Series = ""
		}
		if len(cur.Genres) > 0 {
			patch.Genres = nil
		}
		if cur.Rating != 0 {
			patch.Rating = 0
		}
		if cur.Publisher != "" {
			patch.Publisher = ""
		}
		if cur.Pages != 0 {
			patch.Pages = 0
		}
		if cur.ISBN != "" {
			patch.ISBN = ""
		}
		if err := upsertEnrichment(tx, bookID, mergeProviderMetadata(cur, patch), "done", source); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE book_enrichment SET hardcover_verified = 1, hardcover_status = 'done',
			hardcover_check_after = 0, hardcover_check_attempts = 0 WHERE book_id = ?`, bookID)
		return err
	})
}
