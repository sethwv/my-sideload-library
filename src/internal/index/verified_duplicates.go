package index

import (
	"path"
	"strings"

	"github.com/sethwv/my-sideload-library/internal/epub"
	"github.com/sethwv/my-sideload-library/internal/hardcover"
)

func nativeISBN(raw string) string {
	raw = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "urn:isbn:")
	raw = strings.NewReplacer("-", "", " ", "").Replace(raw)
	total := 0
	switch len(raw) {
	case 13:
		for i, c := range raw {
			if c < '0' || c > '9' {
				return ""
			}
			weight := 1 + 2*(i%2)
			total += int(c-'0') * weight
		}
		if total%10 == 0 {
			return raw
		}
	case 10:
		for i, c := range raw {
			n := int(c - '0')
			if c == 'x' && i == 9 {
				n = 10
			} else if c < '0' || c > '9' {
				return ""
			}
			total += n * (10 - i)
		}
		if total%11 == 0 {
			return raw
		}
	}
	return ""
}

func languageKey(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "und" || raw == "unknown" {
		return ""
	}
	language, _, _ := strings.Cut(strings.ReplaceAll(raw, "_", "-"), "-")
	return language
}

type copyIdentity struct {
	id                                                   int64
	rawTitle, rawAuthor, title, author, lang, file, isbn string
	hardcoverID, source                                  string
	verified                                             bool
}

func sameVerifiedCopy(a, b copyIdentity) bool {
	if a.source == SourceManual || b.source == SourceManual {
		return false
	}
	la, lb := languageKey(a.lang), languageKey(b.lang)
	if la != "" && lb != "" && la != lb {
		return false
	}
	// A matching ISBN embedded in both files is edition evidence. A default
	// provider ISBN is not, especially for translated or omnibus editions.
	if isbn := nativeISBN(a.isbn); isbn != "" && isbn == nativeISBN(b.isbn) {
		return true
	}
	if !a.verified || !b.verified || a.hardcoverID == "" || a.hardcoverID != b.hardcoverID ||
		!strings.EqualFold(strings.TrimSpace(a.title), strings.TrimSpace(b.title)) ||
		a.author == "" || epub.AuthorKey(a.author) != epub.AuthorKey(b.author) {
		return false
	}
	if (la == "" || lb == "") && path.Dir(a.file) != path.Dir(b.file) {
		return false
	}
	for _, c := range []copyIdentity{a, b} {
		if _, ok := hardcover.BestConfidentMatch([]hardcover.Match{{Title: c.title, Authors: []string{c.author}}}, c.rawTitle, c.rawAuthor); !ok {
			return false
		}
	}
	return true
}

func (d *DB) mergeVerifiedCopies(bookID int64, roots []string) error {
	rows, err := d.sql.Query(`SELECT b.id, b.title, b.author, ` + effectiveTitle + `, ` + effectiveAuthor + `,
		COALESCE(b.language, ''), b.file_path, COALESCE(b.identifier, ''), COALESCE(be.hardcover_id, ''),
		COALESCE(be.hardcover_verified, 0), COALESCE(be.source, '') FROM ` + bookFrom)
	if err != nil {
		return err
	}
	var all []copyIdentity
	var current copyIdentity
	for rows.Next() {
		var c copyIdentity
		if err := rows.Scan(&c.id, &c.rawTitle, &c.rawAuthor, &c.title, &c.author, &c.lang, &c.file, &c.isbn, &c.hardcoverID, &c.verified, &c.source); err != nil {
			rows.Close()
			return err
		}
		all = append(all, c)
		if c.id == bookID {
			current = c
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || current.id == 0 {
		return err
	}
	deleted := make(map[int64]bool)
	for _, other := range all {
		if deleted[other.id] || other.id == current.id || !sameVerifiedCopy(current, other) {
			continue
		}
		keep, drop, err := d.pickCanonical(current.id, other.id, roots)
		if err != nil {
			return err
		}
		if err := d.MergeBooks(keep, drop); err != nil {
			return err
		}
		deleted[drop] = true
		if keep == other.id {
			current = other
		}
	}
	return nil
}
