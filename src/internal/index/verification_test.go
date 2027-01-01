package index

import "testing"

func TestVerifiedHardcoverStatusPreservesChaptarrMetadata(t *testing.T) {
	db := openTestDB(t)
	id := insertAuditBook(t, db, "Lightwing (Crown of Hearts and Chaos Book 2)", "Caroline Peckham & Susanne Valenti", "lightwing.epub")
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Lightwing", Series: "Crown of Hearts and Chaos", SeriesIndex: 2, Rating: 4.5}, SourceChaptarr); err != nil {
		t.Fatal(err)
	}
	if err := db.SetHardcoverStatus(id, "no_match"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetHardcoverID(id, "2282747"); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.Count(Filter{HideNoHardcoverMatch: true}); n != 0 {
		t.Fatal("an ID alone was treated as verification")
	}
	candidates, err := db.BooksNeedingHardcoverVerification(50)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("verification candidates = %+v, %v", candidates, err)
	}
	if err := db.ApplyVerifiedMetadata(id, "2282747", MetadataPatch{Title: "Different Provider Edition", Series: "Other Series", SeriesIndex: 99, PublishedDate: "2026-01-20", Rating: 2}); err != nil {
		t.Fatal(err)
	}
	book, _ := db.Get(id)
	if book.Title != "Lightwing" || book.Series != "Crown of Hearts and Chaos" || book.SeriesIndex != 2 ||
		book.PublishedAt != "2026-01-20" || book.Rating != 4.5 {
		t.Fatalf("verification changed primary metadata: %+v", book)
	}
	if source, _ := db.GetEnrichmentSource(id); source != SourceChaptarr {
		t.Fatalf("verification changed provider precedence: %q", source)
	}
	if n, _ := db.Count(Filter{HideNoHardcoverMatch: true}); n != 1 {
		t.Fatal("verified book remains hidden")
	}
	if candidates, err := db.BooksNeedingHardcoverVerification(50); err != nil || len(candidates) != 0 {
		t.Fatalf("successful verification was requeued: %+v, %v", candidates, err)
	}
}

func TestHardcoverVerificationRetriesAreBounded(t *testing.T) {
	db := openTestDB(t)
	id := insertAuditBook(t, db, "Book", "Author", "book.epub")
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Book"}, SourceChaptarr); err != nil {
		t.Fatal(err)
	}
	if err := db.SetHardcoverID(id, "42"); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 5; attempt++ {
		if err := db.FailHardcoverVerification(id, false); err != nil {
			t.Fatal(err)
		}
		candidates, err := db.BooksNeedingHardcoverVerification(50)
		if err != nil || len(candidates) != 0 {
			t.Fatalf("failed lookup retried immediately: %+v, %v", candidates, err)
		}
		if attempt < 5 {
			if _, err := db.sql.Exec(`UPDATE book_enrichment SET hardcover_check_after = 0 WHERE book_id = ?`, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	var after int64
	if err := db.sql.QueryRow(`SELECT hardcover_check_after FROM book_enrichment WHERE book_id = ?`, id).Scan(&after); err != nil || after != -1 {
		t.Fatalf("attempt cap = %d, %v", after, err)
	}
	if err := db.SetHardcoverID(id, "43"); err != nil {
		t.Fatal(err)
	}
	if candidates, err := db.BooksNeedingHardcoverVerification(50); err != nil || len(candidates) != 1 {
		t.Fatalf("new ID did not reset verification: %+v, %v", candidates, err)
	}
	if err := db.FailHardcoverVerification(id, true); err != nil {
		t.Fatal(err)
	}
	if candidates, err := db.BooksNeedingHardcoverVerification(50); err != nil || len(candidates) != 0 {
		t.Fatalf("missing ID retried: %+v, %v", candidates, err)
	}
	if err := db.RetryEnrichmentStatus("no_match"); err != nil {
		t.Fatal(err)
	}
	if candidates, err := db.BooksNeedingHardcoverVerification(50); err != nil || len(candidates) != 1 {
		t.Fatalf("explicit retry did not reset verification: %+v, %v", candidates, err)
	}
}

func TestMissingHardcoverIDSearchRetriesAfterTransientFailure(t *testing.T) {
	db := openTestDB(t)
	id := insertAuditBook(t, db, "Book", "Author", "book.epub")
	if err := db.ApplyEnrichment(id, MetadataPatch{Title: "Book"}, SourceChaptarr); err != nil {
		t.Fatal(err)
	}
	if err := db.SetHardcoverStatus(id, "no_match"); err != nil {
		t.Fatal(err)
	}
	if err := db.FailHardcoverVerification(id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`UPDATE book_enrichment SET hardcover_check_after = 0 WHERE book_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if candidates, err := db.BooksNeedingHardcoverVerification(50); err != nil || len(candidates) != 1 || candidates[0].HardcoverID != "" {
		t.Fatalf("search retry was lost: %+v, %v", candidates, err)
	}
}

func TestDuplicateVerificationDoesNotTrustProviderISBN(t *testing.T) {
	db := openTestDB(t)
	idA := insertAuditBook(t, db, "The Sea of Monsters", "Rick Riordan", "Rick Riordan/The Sea of Monsters/a.epub")
	idB := insertAuditBook(t, db, "Percy Jackson 2 - The Sea of Monsters", "Rick Riordan", "Rick Riordan/The Sea of Monsters/b.epub")
	for _, id := range []int64{idA, idB} {
		if err := db.ApplyEnrichment(id, MetadataPatch{Title: "The Sea of Monsters", ISBN: "9781234567897"}, SourceChaptarr); err != nil {
			t.Fatal(err)
		}
		if err := db.SetHardcoverID(id, "159698"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MergeDuplicateISBN(idB, []string{"/library"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.Count(Filter{}); n != 2 {
		t.Fatal("unverified provider ISBN merged records")
	}
	for _, id := range []int64{idA, idB} {
		if err := db.ConfirmHardcoverMatch(id, "159698"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MergeDuplicateISBN(idB, []string{"/library"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.Count(Filter{}); n != 1 {
		t.Fatal("verified copies did not consolidate")
	}
	live, replacements, err := db.LibraryIdentityLinks()
	if err != nil || !live[idA] || replacements[idB] != idA {
		t.Fatalf("merge identity links missing: %v, %v, %v", live, replacements, err)
	}
}

func TestSameVerifiedCopyRejectsTranslationsAndPoisonedTitles(t *testing.T) {
	base := copyIdentity{
		rawTitle: "The Way of Kings", rawAuthor: "Brandon Sanderson",
		title: "The Way of Kings", author: "Brandon Sanderson",
		hardcoverID: "386446", verified: true, source: SourceHardcover, lang: "en", file: "book/a.epub",
	}
	for _, tt := range []struct {
		name   string
		change func(*copyIdentity)
	}{
		{"poisoned title", func(c *copyIdentity) { c.rawTitle, c.rawAuthor = "The Jungle.epub", "" }},
		{"different language", func(c *copyIdentity) { c.lang = "fr" }},
		{"different collaborators", func(c *copyIdentity) { c.author += " & Translator" }},
		{"manual metadata", func(c *copyIdentity) { c.source = SourceManual }},
		{"unverified ID", func(c *copyIdentity) { c.verified = false }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			other := base
			tt.change(&other)
			if sameVerifiedCopy(base, other) {
				t.Fatal("unsafe duplicate match")
			}
		})
	}
}
