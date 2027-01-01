package index

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func insertAuditBook(t *testing.T, db *DB, title, author, path string) int64 {
	t.Helper()
	res, err := db.sql.Exec(`INSERT INTO books (library_root, file_path, file_size, file_mtime, title, sort_title, author, added_at, updated_at)
		VALUES ('/library', ?, 1, 1, ?, LOWER(?), ?, 1, 1)`, path, title, title, author)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLibraryIntegrityRecoversAndArchives(t *testing.T) {
	db := openTestDB(t)
	id := insertAuditBook(t, db, "Red Rising", "Pierce Brown", "Pierce Brown/Red Rising/book.epub")
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Red Rising"}, SourceChaptarr); err != nil {
		t.Fatal(err)
	}
	if err := db.SetHardcoverID(id, "427473"); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO shelves (id, username, slug, name, created_at) VALUES (1, 'reader', 'club', 'Book Club', 1)`,
		`INSERT INTO shelf_books VALUES (1, 4484, 123), (1, 9999, 456)`,
		`INSERT INTO book_enrichment (book_id, title, hardcover_id, source, updated_at)
		 VALUES (4484, 'Red Rising', '427473', 'chaptarr', 1), (9999, 'Ambiguous Missing Book', '', 'chaptarr', 1)`,
		`INSERT INTO book_locations VALUES (4484, '/old', 'old.epub', 1, 1, 1)`,
	} {
		if _, err := db.sql.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := db.repairLibraryIntegrity(); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := db.ShelfBookIDs(1)
	if err != nil || len(ids) != 1 || !ids[id] {
		t.Fatalf("recovered shelf = %v, %v, want book %d only", ids, err, id)
	}
	var added int64
	if err := db.sql.QueryRow(`SELECT added_at FROM shelf_books WHERE book_id = ?`, id).Scan(&added); err != nil || added != 123 {
		t.Fatalf("membership timestamp = %d, %v", added, err)
	}
	for _, table := range []string{"book_enrichment", "book_locations", "shelf_books"} {
		var n int
		if err := db.sql.QueryRow(`SELECT count(*) FROM ` + table + ` WHERE book_id IN (4484, 9999)`).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s still has %d orphans: %v", table, n, err)
		}
	}
	var archived, unresolved int
	if err := db.sql.QueryRow(`SELECT count(*), count(*) FILTER (WHERE recovered_book_id IS NULL) FROM library_recovery`).Scan(&archived, &unresolved); err != nil || archived != 5 || unresolved != 2 {
		t.Fatalf("archive = %d rows, %d unresolved, %v", archived, unresolved, err)
	}
}

func TestLibraryIntegrityDoesNotGuessBetweenCopies(t *testing.T) {
	db := openTestDB(t)
	for i := range 2 {
		id := insertAuditBook(t, db, "Shared Title", "Author", fmt.Sprintf("copy%d.epub", i))
		if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Shared Title"}, SourceChaptarr); err != nil {
			t.Fatal(err)
		}
		if err := db.SetHardcoverID(id, "42"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.sql.Exec(`INSERT INTO shelves (id, username, slug, name, created_at) VALUES (1, 'u', 's', 'Shelf', 1);
		INSERT INTO shelf_books VALUES (1, 100, 1);
		INSERT INTO book_enrichment (book_id, title, hardcover_id, updated_at) VALUES (100, 'Shared Title', '42', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.repairLibraryIntegrity(); err != nil {
		t.Fatal(err)
	}
	ids, _ := db.ShelfBookIDs(1)
	if len(ids) != 0 {
		t.Fatalf("ambiguous membership was guessed: %v", ids)
	}
	var unresolved int
	if err := db.sql.QueryRow(`SELECT count(*) FROM library_recovery WHERE recovered_book_id IS NULL`).Scan(&unresolved); err != nil || unresolved != 2 {
		t.Fatalf("unresolved archive = %d, %v", unresolved, err)
	}
}

func TestLibraryIntegrityRollbackPreservesRecoveryEvidence(t *testing.T) {
	db := openTestDB(t)
	if _, err := db.sql.Exec(`INSERT INTO book_enrichment (book_id, title, updated_at) VALUES (999, 'Missing', 1);
		CREATE TRIGGER reject_cleanup BEFORE DELETE ON book_enrichment BEGIN SELECT RAISE(ABORT, 'reject cleanup'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.repairLibraryIntegrity(); err == nil {
		t.Fatal("repair unexpectedly succeeded")
	}
	var n int
	if err := db.sql.QueryRow(`SELECT count(*) FROM book_enrichment WHERE book_id = 999`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("original evidence lost: %d, %v", n, err)
	}
	if err := db.sql.QueryRow(`SELECT count(*) FROM library_recovery`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("archive transaction did not roll back: %d, %v", n, err)
	}
}

func TestScanUnavailableRootPreservesBooksAndShelves(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	writeTestEpub(t, filepath.Join(root, "book.epub"), "Book", "Author")
	if err := db.Scan([]string{root}, nil); err != nil {
		t.Fatal(err)
	}
	book, _ := db.List(SortTitle, false, 1, 10, Filter{})
	id := book[0].ID
	if _, err := db.sql.Exec(`INSERT INTO shelf_books VALUES (1, ?, 1)`, id); err != nil {
		t.Fatal(err)
	}
	if err := db.Scan([]string{root, filepath.Join(root, "unavailable")}, nil); err == nil {
		t.Fatal("incomplete scan unexpectedly succeeded")
	}
	if got, err := db.Get(id); err != nil || got == nil {
		t.Fatalf("incomplete scan removed book: %v, %v", got, err)
	}
	if ids, _ := db.ShelfBookIDs(1); !ids[id] {
		t.Fatal("incomplete scan removed membership")
	}
}

func TestScanRenamePreservesIdentityAndDeletionArchives(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	old := filepath.Join(root, "old.epub")
	next := filepath.Join(root, "new.epub")
	writeTestEpub(t, old, "Book", "Author")
	if err := db.Scan([]string{root}, nil); err != nil {
		t.Fatal(err)
	}
	books, _ := db.List(SortTitle, false, 1, 10, Filter{})
	id := books[0].ID
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Book"}, SourceChaptarr); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`INSERT INTO shelf_books VALUES (1, ?, 1)`, id); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, next); err != nil {
		t.Fatal(err)
	}
	if err := db.Scan([]string{root}, nil); err != nil {
		t.Fatal(err)
	}
	book, err := db.Get(id)
	if err != nil || book == nil || book.FilePath != "new.epub" {
		t.Fatalf("renamed book = %+v, %v", book, err)
	}
	if err := os.Remove(next); err != nil {
		t.Fatal(err)
	}
	if err := db.Scan([]string{root}, nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.Count(Filter{}); n != 0 {
		t.Fatalf("deleted book still listed: %d", n)
	}
	var active, archived int
	if err := db.sql.QueryRow(`SELECT count(*) FROM book_enrichment WHERE book_id = ?`, id).Scan(&active); err != nil || active != 0 {
		t.Fatalf("deleted enrichment remains: %d, %v", active, err)
	}
	if err := db.sql.QueryRow(`SELECT count(*) FROM library_recovery WHERE original_book_id = ?`, id).Scan(&archived); err != nil || archived < 3 {
		t.Fatalf("deletion evidence missing: %d, %v", archived, err)
	}
}

func TestEffectiveTitleSortAndAuthorAliases(t *testing.T) {
	db := openTestDB(t)
	id := insertAuditBook(t, db, "Edmond Rostand - Cyrano", "Nisha J Tuli", "cyrano.epub")
	insertAuditBook(t, db, "A Delta", "Nisha J. Tuli & Another Author", "delta.epub")
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Cyrano"}, SourceChaptarr); err != nil {
		t.Fatal(err)
	}
	books, err := db.List(SortTitle, false, 1, 1, Filter{})
	if err != nil || len(books) != 1 || books[0].ID != id || books[0].SortTitle != "cyrano" {
		t.Fatalf("effective sorting = %+v, %v", books, err)
	}
	authors, err := db.ListAuthors(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, author := range authors {
		if author.Name != "Another Author" && author.Count != 2 {
			t.Errorf("initial variants not grouped: %+v", authors)
		}
	}
	for _, name := range []string{"Nisha J Tuli", "Nisha J. Tuli"} {
		if n, err := db.Count(Filter{Author: name}); err != nil || n != 2 {
			t.Errorf("author filter %q = %d, %v", name, n, err)
		}
	}
}

func TestMetadataRepairIsTargetedAndPreservesManualEdits(t *testing.T) {
	db := openTestDB(t)
	id := insertAuditBook(t, db, "The Jungle.epub", "", "Upton Sinclair/The Jungle/book.epub")
	manual := insertAuditBook(t, db, "My Title", "Author", "manual.epub")
	dateID := insertAuditBook(t, db, "Dated Book", "Author", "date.epub")
	// Simulate the old confidence bypass and date placeholder merge.
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "The Way of Kings", Author: "Brandon Sanderson"}, SourceHardcover); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMetadata(manual, MetadataPatch{Title: "Deliberate Manual Title", PublishedDate: "0101-01-01"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`INSERT INTO book_enrichment (book_id, title, published_date, source, status, updated_at)
		VALUES (?, 'Dated Book', '0101-01-01T00:00:00+00:00', 'chaptarr', 'done', 1)`, dateID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`DELETE FROM meta WHERE key = 'library_metadata_repaired_v1'`); err != nil {
		t.Fatal(err)
	}
	if err := db.repairMetadata(); err != nil {
		t.Fatal(err)
	}
	book, _ := db.Get(id)
	if book.Title != "The Jungle.epub" || book.Author != "" {
		t.Fatalf("poisoned match not removed: %+v", book)
	}
	book, _ = db.Get(manual)
	if book.Title != "Deliberate Manual Title" || book.PublishedAt != "0101-01-01" {
		t.Fatalf("manual metadata changed: %+v", book)
	}
	book, _ = db.Get(dateID)
	if book.PublishedAt != "" {
		t.Fatalf("placeholder still displayed: %+v", book)
	}
	if err := db.ApplyEnrichment(dateID, MetadataPatch{PublishedDate: "2021-01-01"}, SourceChaptarr); err != nil {
		t.Fatal(err)
	}
	book, _ = db.Get(dateID)
	if book.PublishedAt != "2021-01-01" {
		t.Fatalf("valid date blocked: %+v", book)
	}
	if err := db.ApplyEnrichment(manual, MetadataPatch{Title: "Provider Title"}, SourceHardcover); err != nil {
		t.Fatal(err)
	}
	book, _ = db.Get(manual)
	if book.Title != "Deliberate Manual Title" {
		t.Fatal("provider overwrote manual metadata")
	}
}

func TestOpenAppliesLibraryRepairsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	id := insertAuditBook(t, db, "The Hobbit", "J. R. R. Tolkien", "Tolkien/The Hobbit/book.epub")
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Tolkien Illustrated Editions Set (3 Books): The Hobbit"}, SourceHardcover); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`DELETE FROM meta WHERE key = 'library_metadata_repaired_v1'`,
		`INSERT INTO book_enrichment (book_id, title, hardcover_id, updated_at) VALUES (100, 'The Hobbit', '42', 1)`,
		`INSERT INTO shelves (id, username, slug, name, created_at) VALUES (1, 'u', 's', 'Shelf', 1)`,
		`INSERT INTO shelf_books VALUES (1, 100, 1)`,
	} {
		if _, err := db.sql.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	book, err := db.Get(id)
	if err != nil || book.Title != "The Hobbit" || book.HasCover || book.FileMtime != -1 {
		t.Fatalf("upgrade did not quarantine bundle match: %+v, %v", book, err)
	}
	var archived int
	if err := db.sql.QueryRow(`SELECT count(*) FROM library_recovery`).Scan(&archived); err != nil || archived < 4 {
		t.Fatalf("upgrade archive missing: %d, %v", archived, err)
	}
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Later Provider Value"}, SourceHardcover); err != nil {
		t.Fatal(err)
	}
	if err := db.repairMetadata(); err != nil {
		t.Fatal(err)
	}
	book, _ = db.Get(id)
	if book.Title != "Later Provider Value" {
		t.Fatal("one-time repair repeated")
	}
}

func TestAuthorInitialAliasesDoNotMergeDifferentPeople(t *testing.T) {
	db := openTestDB(t)
	for i, author := range []string{"J.R.R. Tolkien", "J. R. R. Tolkien", "J. Tolkien", "P.C. Cast & Kristin Cast"} {
		insertAuditBook(t, db, fmt.Sprintf("Book %d", i), author, fmt.Sprintf("book%d.epub", i))
	}
	for name, count := range map[string]int{"J.R.R. Tolkien": 2, "J. Tolkien": 1, "P. C. Cast": 1, "Kristin Cast": 1} {
		if n, err := db.Count(Filter{Author: name}); err != nil || n != count {
			t.Errorf("filter %q = %d, %v, want %d", name, n, err, count)
		}
	}
}

func TestAuthorInitialVariantsCountEachBookOnce(t *testing.T) {
	db := openTestDB(t)
	insertAuditBook(t, db, "Book", "Nisha J Tuli & Nisha J. Tuli", "book.epub")
	authors, err := db.ListAuthors(Filter{})
	if err != nil || len(authors) != 1 || authors[0].Count != 1 {
		t.Fatalf("duplicate author count = %+v, %v", authors, err)
	}
}

func TestLateProviderStatusDoesNotRecreateDeletedBookEnrichment(t *testing.T) {
	db := openTestDB(t)
	for _, update := range []func() error{
		func() error { return db.SetHardcoverID(999, "42") },
		func() error { return db.SetHardcoverStatus(999, "done") },
		func() error { return db.SetChaptarrStatus(999, "done") },
		func() error { return db.SetEnrichmentStatus(999, "no_match") },
		func() error { return db.SetEnrichmentRetry(999) },
	} {
		if err := update(); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.sql.QueryRow(`SELECT count(*) FROM book_enrichment`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("late writes created %d orphans: %v", n, err)
	}
}
