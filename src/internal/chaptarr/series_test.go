package chaptarr

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseSeriesTitleCombinedValues(t *testing.T) {
	tests := []struct {
		raw   string
		name  string
		index float64
	}{
		{"", "", 0},
		{"  Standalone Series  ", "Standalone Series", 0},
		{"Mistborn #1", "Mistborn", 1},
		{"Novellas #6.5", "Novellas", 6.5},
		{"Prequels #0", "Prequels", 0},
		{"Throne of Glass #2, 2, part 1", "Throne of Glass", 2},
		{"The Heroes of Olympus #2.5; Camp Half-Blood Chronicles #7.5", "The Heroes of Olympus", 2.5},
		{"Dune #1, 1, part 1 of 3, 1, part 2/2; Dune Universe #14", "Dune", 1},
		{"Six of Crows #2, 2, Part 1, 2, Part 2; Grishaverse #5", "Six of Crows", 2},
		{"Millennium #2; Millennium Split-Volume Edition #3A", "Millennium", 2},
		{"The Witcher #0.5, 0.5, part 1/6; The Witcher (Publication order) #1", "The Witcher", 0.5},
		{"A Good Girl's Guide to Murder #0.5, 1-2", "A Good Girl's Guide to Murder", 0.5},
		{"The Thin Man #2-3", "The Thin Man", 2},
		{"源氏物語 #1-56; 源氏物語 #1-9", "源氏物語", 1},
		{"Le Comte de Monte-Cristo / The Count of Monte Cristo #1/5, 2/2, 2/4", "Le Comte de Monte-Cristo / The Count of Monte Cristo", 1},
		{"  First Series #3 ; Second Series #10  ", "First Series", 3},
		{"First Series; Second Series #10", "First Series", 0},
		{"Series #unknown", "Series #unknown", 0},
		{"Series #1abc", "Series #1abc", 0},
		{"Series #1.2.3", "Series #1.2.3", 0},
		{"Series #" + strings.Repeat("9", 400), "Series", 0},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			name, index := ParseSeriesTitle(tt.raw)
			if name != tt.name || index != tt.index {
				t.Errorf("ParseSeriesTitle(%q) = (%q, %v), want (%q, %v)", tt.raw, name, index, tt.name, tt.index)
			}
		})
	}
}

func TestClientDoesNotRestoreOldSeriesCache(t *testing.T) {
	srv, requests := countingChaptarrServer(t)
	oldScope := fmt.Sprintf("%x", sha256.Sum256([]byte("v2\x00"+srv.URL)))
	store := &memoryCacheStore{}
	if err := store.SaveChaptarrCache(oldScope, []Book{{
		ID: 5260, Title: "Crown of Midnight", Series: "Throne of Glass #2, 2, part 1",
	}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	client := New(true, srv.URL, "test-key")
	if err := client.SetCacheStore(store); err != nil {
		t.Fatal(err)
	}
	books, fromCache, err := client.ListBooksCached(context.Background(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if fromCache || len(books) != 1 || books[0].Title != "Mistborn" {
		t.Fatalf("catalog = (%+v, fromCache=%t), want fresh catalog", books, fromCache)
	}
	if got := atomic.LoadInt32(requests); got != 1 {
		t.Errorf("catalog requests = %d, want 1", got)
	}
}
