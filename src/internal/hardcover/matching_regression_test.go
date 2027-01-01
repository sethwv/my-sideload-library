package hardcover

import "testing"

func TestLibraryMatchingRegressions(t *testing.T) {
	for _, tt := range []struct {
		known, author, candidate string
		want                     bool
	}{
		{"The Jungle.epub", "", "The Way of Kings", false},
		{"The Jungle.epub", "", "The Jungle", true},
		{"The Jungle.epub", "Unknown", "The Way of Kings", false},
		{"Microsoft Word - The razor's edge_partie deux.doc", "", "Microsoft Word - Rise of the Blade eBook.doc", false},
		{"Microsoft Word - The razor's edge_partie deux.doc", "", "The Razor's Edge", true},
		{"The Hobbit", "", "J. R. R. Tolkien Illustrated Editions Set: Illustrated by the Author (3 Books): The Hobbit, The Silmarillion, The Lord of the Rings", false},
		{"The Hobbit", "J.R.R. Tolkien", "The Hobbit (3 Books)", false},
		{"Collected Poems", "", "Collected Poems", true},
		{"Lightwing (Crown of Hearts and Chaos Book 2)", "", "Lightwing", true},
		{"The Eye of the Bedlam Bride: Dungeon Crawler Carl Book 6", "", "The Eye of the Bedlam Bride", true},
		{"Madame Bovary, by Gustave Flaubert 11th ed", "", "Madame Bovary", true},
		{"All (Dead) Girls Lie", "", "All (Dead) Girls Lie", true},
		{"It", "", "Dune", false},
		{"!!!", "", "Anything", false},
		{"", "", "Anything", false},
	} {
		t.Run(tt.known+"/"+tt.candidate, func(t *testing.T) {
			authors := []string{tt.author}
			_, ok := BestConfidentMatch([]Match{{Title: tt.candidate, Authors: authors}}, tt.known, tt.author)
			if ok != tt.want {
				t.Errorf("matching %q to %q = %t, want %t", tt.known, tt.candidate, ok, tt.want)
			}
		})
	}
}
