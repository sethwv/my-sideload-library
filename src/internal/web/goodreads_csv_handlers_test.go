package web

import (
	"bytes"
	"encoding/csv"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func uploadGoodreadsCSV(t *testing.T, server *Server, content string) *httptest.ResponseRecorder {
	t.Helper()
	initial := authenticatedRequest(t, server, http.MethodPost, "/account/connections/goodreads", "reader", nil)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("csrf_token", server.Auth.CSRFToken(initial)); err != nil {
		t.Fatal(err)
	}
	file, err := writer.CreateFormFile("file", "library.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/account/connections/goodreads", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	for _, cookie := range initial.Cookies() {
		req.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	server.Auth.RequireFull(server.Auth.RequireCSRF(http.HandlerFunc(server.AccountGoodreadsUpload))).ServeHTTP(recorder, req)
	return recorder
}

func TestGoodreadsCSVUploadAndShelfSelection(t *testing.T) {
	server := newGoodreadsTestServer(t)
	bookID := addTestBook(t, server.DB)
	book, err := server.DB.Get(bookID)
	if err != nil {
		t.Fatal(err)
	}
	var export bytes.Buffer
	writer := csv.NewWriter(&export)
	if err := writer.WriteAll([][]string{
		{"Book Id", "Title", "Author", "Exclusive Shelf", "Bookshelves", "Date Added"},
		{"1", book.Title, book.Author, "read", "fiction", "2024/01/02"},
	}); err != nil {
		t.Fatal(err)
	}
	recorder := uploadGoodreadsCSV(t, server, export.String())
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "Goodreads import saved") {
		t.Fatalf("upload: %d %s", recorder.Code, recorder.Body.String())
	}
	stored, _ := server.Users.ListConnections("reader")
	if len(stored) != 1 || stored[0].SourceMode != "csv" || stored[0].RemoteUserID != "" || !stored[0].Enabled {
		t.Fatalf("incorrect CSV connection: %+v", stored)
	}
	recorder = postGoodreadsForm(t, server, server.AccountGoodreadsShelves, "/account/connections/goodreads/shelves", url.Values{"shelf-read": {"on"}})
	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("selection: %d %s", recorder.Code, recorder.Body.String())
	}
	shelves := goodreadsLocalShelves(t, server)
	if len(shelves) != 1 || shelves[0].RemoteKey != "read" {
		t.Fatalf("unexpected local shelves: %+v", shelves)
	}
	books, err := server.DB.ShelfBookIDs(shelves[0].ID)
	if err != nil || !books[bookID] {
		t.Fatalf("CSV did not match local book: %+v, %v", books, err)
	}
}

func TestGoodreadsCSVFailuresPreserveExistingImport(t *testing.T) {
	server := newGoodreadsTestServer(t)
	seedGoodreads(t, server, "csv", "")
	before, _ := server.Users.ConnectionShelves("reader", "goodreads")
	for _, content := range []string{"not a Goodreads CSV", "Book Id,Title,Exclusive Shelf,Bookshelves\n", strings.Repeat("x", (10<<20)+1)} {
		recorder := uploadGoodreadsCSV(t, server, content)
		if recorder.Code != http.StatusOK && recorder.Code != http.StatusBadRequest && recorder.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("invalid upload did not render safe error: %d", recorder.Code)
		}
		after, _ := server.Users.ConnectionShelves("reader", "goodreads")
		if !reflect.DeepEqual(before, after) {
			t.Fatal("failed CSV upload modified existing shelves")
		}
	}
}
