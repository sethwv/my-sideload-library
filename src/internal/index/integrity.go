package index

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/sethwv/my-sideload-library/internal/epub"
	"github.com/sethwv/my-sideload-library/internal/hardcover"
)

// archiveRows preserves complete original rows before cleanup. Keep this table
// excluded from diagnostics: archived rows may include otherwise excluded data.
func archiveRows(tx *sql.Tx, table, where string, args ...any) error {
	switch table {
	case "books", "book_enrichment", "shelf_books", "book_locations":
	default:
		return fmt.Errorf("invalid recovery table %q", table)
	}
	rows, err := tx.Query(`SELECT t.* FROM `+table+` t WHERE `+where, args...)
	if err != nil {
		return err
	}
	columns, err := rows.Columns()
	if err != nil {
		rows.Close()
		return err
	}
	type record struct {
		id   int64
		data []byte
	}
	var records []record
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return err
		}
		fields := make(map[string]any, len(columns))
		var id int64
		for i, column := range columns {
			fields[column] = values[i]
			if column == "book_id" || table == "books" && column == "id" {
				id, _ = values[i].(int64)
			}
		}
		data, err := json.Marshal(fields)
		if err != nil {
			rows.Close()
			return err
		}
		records = append(records, record{id, data})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, r := range records {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO library_recovery (table_name, original_book_id, record_json) VALUES (?, ?, ?)`,
			table, r.id, string(r.data)); err != nil {
			return err
		}
	}
	return nil
}

// deleteBookRows does not rely on per-connection foreign_keys pragmas or on the
// legacy shelf table having foreign keys. All dependent cleanup is atomic.
func deleteBookRows(tx *sql.Tx, id int64, archive bool) error {
	if archive {
		if err := archiveRows(tx, "books", "t.id = ?", id); err != nil {
			return err
		}
	}
	for _, table := range []string{"shelf_books", "book_locations", "book_enrichment"} {
		if archive {
			if err := archiveRows(tx, table, "t.book_id = ?", id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE book_id = ?`, id); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`DELETE FROM books WHERE id = ?`, id)
	return err
}

type recoveryRecord struct {
	BookID      int64  `json:"book_id"`
	ShelfID     int64  `json:"shelf_id"`
	AddedAt     int64  `json:"added_at"`
	Title       string `json:"title"`
	Author      string `json:"author"`
	HardcoverID string `json:"hardcover_id"`
	Root        string `json:"library_root"`
	Path        string `json:"file_path"`
	Size        int64  `json:"file_size"`
	Mtime       int64  `json:"file_mtime"`
}

// repairLibraryIntegrity recovers only unambiguous identities. Unresolved
// records stay archived and can be reconsidered after a later successful scan.
func (d *DB) repairLibraryIntegrity() error {
	return d.withTx(func(tx *sql.Tx) error {
		for _, table := range []string{"book_enrichment", "shelf_books", "book_locations"} {
			if err := archiveRows(tx, table, "NOT EXISTS (SELECT 1 FROM books b WHERE b.id = t.book_id)"); err != nil {
				return err
			}
		}
		rows, err := tx.Query(`SELECT table_name, original_book_id, record_json FROM library_recovery
			WHERE recovered_book_id IS NULL AND NOT EXISTS (SELECT 1 FROM books b WHERE b.id = original_book_id)`)
		if err != nil {
			return err
		}
		type history struct {
			enrichment recoveryRecord
			locations  []recoveryRecord
			shelves    []recoveryRecord
		}
		old := make(map[int64]*history)
		for rows.Next() {
			var table, data string
			var id int64
			if err := rows.Scan(&table, &id, &data); err != nil {
				rows.Close()
				return err
			}
			var r recoveryRecord
			if err := json.Unmarshal([]byte(data), &r); err != nil {
				rows.Close()
				return err
			}
			if old[id] == nil {
				old[id] = &history{}
			}
			switch table {
			case "book_enrichment":
				old[id].enrichment = r
			case "books", "book_locations":
				old[id].locations = append(old[id].locations, r)
			case "shelf_books":
				old[id].shelves = append(old[id].shelves, r)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for oldID, h := range old {
			candidates := make(map[int64]bool)
			for _, loc := range h.locations {
				var id int64
				err := tx.QueryRow(`SELECT id FROM books WHERE library_root = ? AND file_path = ? AND file_size = ? AND file_mtime = ?`,
					loc.Root, loc.Path, loc.Size, loc.Mtime).Scan(&id)
				if err != nil && err != sql.ErrNoRows {
					return err
				}
				if err == nil {
					candidates[id] = true
				}
			}
			e := h.enrichment
			if e.Title != "" && (e.HardcoverID != "" || e.Author != "") {
				matches, err := tx.Query(`SELECT b.id, b.title, b.author, `+effectiveTitle+`, `+effectiveAuthor+`
					FROM `+bookFrom+` WHERE LOWER(TRIM(`+effectiveTitle+`)) = LOWER(TRIM(?))
					AND ((? != '' AND be.hardcover_id = ?) OR (? = '' AND ? != '' AND library_has_author(`+effectiveAuthor+`, ?)))`,
					e.Title, e.HardcoverID, e.HardcoverID, e.HardcoverID, e.Author, e.Author)
				if err != nil {
					return err
				}
				for matches.Next() {
					var id int64
					var rawTitle, rawAuthor, title, author string
					if err := matches.Scan(&id, &rawTitle, &rawAuthor, &title, &author); err != nil {
						matches.Close()
						return err
					}
					// A previously poisoned title must not become recovery evidence.
					if _, ok := hardcover.BestConfidentMatch([]hardcover.Match{{Title: title, Authors: []string{author}}}, rawTitle, rawAuthor); ok {
						candidates[id] = true
					}
				}
				err = matches.Err()
				matches.Close()
				if err != nil {
					return err
				}
			}
			if len(candidates) != 1 {
				continue
			}
			var recovered int64
			for id := range candidates {
				recovered = id
			}
			for _, shelf := range h.shelves {
				if _, err := tx.Exec(`INSERT OR IGNORE INTO shelf_books (shelf_id, book_id, added_at)
					SELECT id, ?, ? FROM shelves WHERE id = ?`, recovered, shelf.AddedAt, shelf.ShelfID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`UPDATE library_recovery SET recovered_book_id = ? WHERE original_book_id = ? AND recovered_book_id IS NULL`, recovered, oldID); err != nil {
				return err
			}
		}
		for _, table := range []string{"shelf_books", "book_locations", "book_enrichment"} {
			if _, err := tx.Exec(`DELETE FROM ` + table + ` WHERE NOT EXISTS (SELECT 1 FROM books b WHERE b.id = book_id)`); err != nil {
				return err
			}
		}
		return nil
	})
}

// repairMetadata runs once, archiving rejected matches before requeuing only
// those records. Manual metadata and healthy provider matches stay intact.
func (d *DB) repairMetadata() error {
	return d.withTx(func(tx *sql.Tx) error {
		const marker = "library_metadata_repaired_v1"
		var done string
		if err := tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, marker).Scan(&done); err == nil {
			return nil
		} else if err != sql.ErrNoRows {
			return err
		}
		rows, err := tx.Query(`SELECT b.id, b.title, b.author, be.title, COALESCE(be.author, b.author), be.published_date, b.published_date, be.source
			FROM books b JOIN book_enrichment be ON be.book_id = b.id WHERE be.source != 'manual'`)
		if err != nil {
			return err
		}
		type repair struct {
			id      int64
			reject  bool
			date    string
			requeue bool
		}
		var repairs []repair
		for rows.Next() {
			var id int64
			var rawTitle, rawAuthor, author, source string
			var title, date, scannedDate sql.NullString
			if err := rows.Scan(&id, &rawTitle, &rawAuthor, &title, &author, &date, &scannedDate, &source); err != nil {
				rows.Close()
				return err
			}
			reject := false
			if source == SourceHardcover && title.String != "" {
				_, ok := hardcover.BestConfidentMatch([]hardcover.Match{{Title: title.String, Authors: []string{author}}}, rawTitle, rawAuthor)
				reject = !ok
			}
			normalized := epub.NormalizePublicationDate(date.String)
			requeue := normalized == "" && (strings.TrimSpace(date.String) != "" ||
				(strings.TrimSpace(scannedDate.String) != "" && epub.NormalizePublicationDate(scannedDate.String) == ""))
			if reject || normalized != date.String || requeue {
				repairs = append(repairs, repair{id, reject, normalized, requeue})
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, r := range repairs {
			if err := archiveRows(tx, "book_enrichment", "t.book_id = ?", r.id); err != nil {
				return err
			}
			if r.reject {
				if err := archiveRows(tx, "books", "t.id = ?", r.id); err != nil {
					return err
				}
				if _, err := tx.Exec(`DELETE FROM book_enrichment WHERE book_id = ?`, r.id); err != nil {
					return err
				}
				// An earlier match may also have supplied the cover. Force the
				// next scan to restore native metadata/cover from the EPUB.
				if _, err := tx.Exec(`UPDATE books SET cover_path = NULL, has_cover = 0, file_mtime = -1 WHERE id = ?`, r.id); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec(`UPDATE book_enrichment SET published_date = ?,
					status = CASE WHEN ? THEN '' ELSE status END WHERE book_id = ?`,
					nullIfEmpty(r.date), r.requeue, r.id); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(`INSERT INTO meta (key, value) VALUES (?, 'done')`, marker)
		return err
	})
}
