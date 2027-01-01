package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/sethwv/my-sideload-library/internal/hardcover"
	"github.com/sethwv/my-sideload-library/internal/index"
)

func TestVerifyStoredHardcoverMatches(t *testing.T) {
	for _, tt := range []struct {
		name, records string
		visible       int
	}{
		{"verified match", `[{"id":42,"title":"Lightwing","release_date":"2026-01-20"}]`, 1},
		{"missing ID", `[]`, 0},
		{"unrelated ID", `[{"id":42,"title":"The Way of Kings"}]`, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newAccountTestServer(t)
			id := addTestBook(t, s.DB)
			if err := s.DB.ApplyEnrichment(id, index.MetadataPatch{Title: "Lightwing", Series: "Chaptarr Series", SeriesIndex: 2}, index.SourceChaptarr); err != nil {
				t.Fatal(err)
			}
			if err := s.DB.SetHardcoverID(id, "42"); err != nil {
				t.Fatal(err)
			}
			if err := s.DB.SetHardcoverStatus(id, "no_match"); err != nil {
				t.Fatal(err)
			}
			requests := 0
			s.Hardcover = hardcover.NewWithTransport(true, "test-token", enrichmentRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":{"books":` + tt.records + `}}`))}, nil
			}))
			s.verifyStoredHardcoverMatches(context.Background())
			s.verifyStoredHardcoverMatches(context.Background())
			if requests != 1 {
				t.Fatalf("lookup count = %d, want one bounded batch", requests)
			}
			if n, err := s.DB.Count(index.Filter{HideNoHardcoverMatch: true}); err != nil || n != tt.visible {
				t.Fatalf("visible books = %d, %v, want %d", n, err, tt.visible)
			}
			book, _ := s.DB.Get(id)
			if book.Title != "Lightwing" || book.Series != "Chaptarr Series" || book.SeriesIndex != 2 {
				t.Fatalf("verification replaced Chaptarr metadata: %+v", book)
			}
		})
	}
}

func TestVerifyChaptarrNoMatchWithoutStoredID(t *testing.T) {
	s := newAccountTestServer(t)
	id := addTestBook(t, s.DB)
	if err := s.DB.ApplyEnrichment(id, index.MetadataPatch{Title: "Lightwing", Author: "Caroline Peckham", Series: "Crown of Hearts and Chaos", SeriesIndex: 2}, index.SourceChaptarr); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.SetHardcoverStatus(id, "no_match"); err != nil {
		t.Fatal(err)
	}
	queries := 0
	s.Hardcover = hardcover.NewWithTransport(true, "test-token", enrichmentRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		var request struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		queries++
		body := `{"data":{"books_by_pk":{}}}`
		if strings.Contains(request.Query, "query Search") {
			body = `{"data":{"search":{"results":{"hits":[{"document":{"id":"42","title":"Lightwing","author_names":["Caroline Peckham"],"release_date":"2026-01-20"}}]}}}}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	s.verifyStoredHardcoverMatches(context.Background())
	s.verifyStoredHardcoverMatches(context.Background())
	if queries != 2 {
		t.Fatalf("requests = %d, want search and detail once", queries)
	}
	if n, err := s.DB.Count(index.Filter{HideNoHardcoverMatch: true}); err != nil || n != 1 {
		t.Fatalf("repaired book remains hidden: %d, %v", n, err)
	}
	book, _ := s.DB.Get(id)
	if book.Title != "Lightwing" || book.Series != "Crown of Hearts and Chaos" || book.SeriesIndex != 2 || book.PublishedAt != "2026-01-20" {
		t.Fatalf("verification replaced Chaptarr identity: %+v", book)
	}
}
