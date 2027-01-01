package index

import (
	"database/sql"

	"github.com/sethwv/my-sideload-library/internal/chaptarr"
)

// repairChaptarrSeries fixes values imported by the old combined-series parser.
// Run once on upgrade, without re-fetching metadata or touching manual/Hardcover
// edits, EPUB metadata, or unrelated enrichment fields.
func (d *DB) repairChaptarrSeries() error {
	const marker = "chaptarr_series_repaired_v1"
	return d.withTx(func(tx *sql.Tx) error {
		var done string
		err := tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, marker).Scan(&done)
		if err == nil {
			return nil
		}
		if err != sql.ErrNoRows {
			return err
		}
		rows, err := tx.Query(`SELECT book_id, series FROM book_enrichment
			WHERE source = 'chaptarr' AND (INSTR(series, '#') > 0 OR INSTR(series, ';') > 0)
			ORDER BY book_id`)
		if err != nil {
			return err
		}
		type repair struct {
			id    int64
			name  string
			index float64
		}
		var repairs []repair
		for rows.Next() {
			var id int64
			var raw string
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			name, index := chaptarr.ParseSeriesTitle(raw)
			if name != "" && name != raw {
				repairs = append(repairs, repair{id, name, index})
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, r := range repairs {
			if _, err := tx.Exec(`UPDATE book_enrichment SET series = ?, series_index = ? WHERE book_id = ?`,
				r.name, r.index, r.id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`INSERT INTO meta (key, value) VALUES (?, 'done')`, marker)
		return err
	})
}
