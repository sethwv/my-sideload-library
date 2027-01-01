package index

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestOpenRepairsChaptarrSeries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	tests := []struct {
		source    string
		raw       string
		oldIndex  float64
		wantName  string
		wantIndex float64
	}{
		{SourceChaptarr, "Throne of Glass #2, 2, part 1", 0, "Throne of Glass", 2},
		{SourceChaptarr, "Dune #2; Dune Universe", 16, "Dune", 2},
		{SourceChaptarr, "Six of Crows #2, 2, Part 1; Grishaverse", 5, "Six of Crows", 2},
		{SourceChaptarr, "The Witcher #0.5, 0.5, part 1/6; Publication order", 1, "The Witcher", 0.5},
		{SourceChaptarr, "First Series; Second Series", 10, "First Series", 0},
		{SourceChaptarr, "Already Clean", 7, "Already Clean", 7},
		{SourceChaptarr, "Series #unknown", 3, "Series #unknown", 3},
		{SourceManual, "Throne of Glass #2, 2, part 1", 9, "Throne of Glass #2, 2, part 1", 9},
		{SourceHardcover, "Dune #2; Dune Universe", 16, "Dune #2; Dune Universe", 16},
	}
	for i, tt := range tests {
		_, err := db.sql.Exec(`INSERT INTO books
			(id, file_path, file_size, file_mtime, title, sort_title, series, series_index, added_at, updated_at)
			VALUES (?, ?, 1, 1, 'Title', 'title', 'EPUB Series', 99, 1, 1)`, i+1, fmt.Sprintf("/book%d.epub", i))
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.sql.Exec(`INSERT INTO book_enrichment
			(book_id, series, series_index, source, status, chaptarr_status, title, description, updated_at)
			VALUES (?, ?, ?, ?, 'done', 'done', 'Provider Title', 'Keep description', 123)`,
			i+1, tt.raw, tt.oldIndex, tt.source)
		if err != nil {
			t.Fatal(err)
		}
	}
	// Simulate a database created before the repair was introduced.
	if _, err := db.sql.Exec(`DELETE FROM meta WHERE key = 'chaptarr_series_repaired_v1'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		var name, source, status, providerStatus, title, description, scannedSeries string
		var index, scannedIndex float64
		var updatedAt int64
		err := db.sql.QueryRow(`SELECT be.series, be.series_index, be.source, be.status, be.chaptarr_status,
			be.title, be.description, be.updated_at, b.series, b.series_index
			FROM book_enrichment be JOIN books b ON b.id = be.book_id WHERE book_id = ?`, i+1).
			Scan(&name, &index, &source, &status, &providerStatus, &title, &description, &updatedAt, &scannedSeries, &scannedIndex)
		if err != nil {
			t.Fatal(err)
		}
		if name != tt.wantName || index != tt.wantIndex {
			t.Errorf("book %d: series = (%q, %v), want (%q, %v)", i+1, name, index, tt.wantName, tt.wantIndex)
		}
		if source != tt.source || status != "done" || providerStatus != "done" ||
			title != "Provider Title" || description != "Keep description" || updatedAt != 123 ||
			scannedSeries != "EPUB Series" || scannedIndex != 99 {
			t.Errorf("book %d: repair changed unrelated metadata", i+1)
		}
	}
	// A completed upgrade must not reinterpret subsequent values on restart.
	if _, err := db.sql.Exec(`UPDATE book_enrichment SET series = 'Later Series #8', series_index = 4 WHERE book_id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := db.repairChaptarrSeries(); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := db.sql.QueryRow(`SELECT series FROM book_enrichment WHERE book_id = 1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Later Series #8" {
		t.Errorf("repair ran again: series = %q", name)
	}
}

func TestRepairChaptarrSeriesRollsBackOnFailure(t *testing.T) {
	db := openTestDB(t)
	for _, query := range []string{
		`DELETE FROM meta WHERE key = 'chaptarr_series_repaired_v1'`,
		`INSERT INTO book_enrichment (book_id, series, series_index, source, updated_at)
		 VALUES (1, 'Series #1, 1, part 1', 0, 'chaptarr', 1), (2, 'Series #2; Other', 9, 'chaptarr', 1)`,
		`CREATE TRIGGER reject_series_repair BEFORE UPDATE ON book_enrichment
		 WHEN NEW.book_id = 2 BEGIN SELECT RAISE(ABORT, 'reject repair'); END`,
	} {
		if _, err := db.sql.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.repairChaptarrSeries(); err == nil {
		t.Fatal("expected repair failure")
	}
	var name string
	if err := db.sql.QueryRow(`SELECT series FROM book_enrichment WHERE book_id = 1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Series #1, 1, part 1" {
		t.Errorf("repair was not rolled back: %q", name)
	}
	if _, found, err := db.GetMeta("chaptarr_series_repaired_v1"); err != nil || found {
		t.Fatalf("repair marker = (found=%t, err=%v), want absent", found, err)
	}
}
