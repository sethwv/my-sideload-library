package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/sethwv/my-sideload-library/internal/connections"
	"github.com/sethwv/my-sideload-library/internal/index"
	"github.com/sethwv/my-sideload-library/internal/users"
)

func newGoodreadsTestServer(t *testing.T) *Server {
	t.Helper()
	server := newAccountTestServer(t)
	if err := server.Users.Create("reader", "password", users.RoleMember, true, ""); err != nil {
		t.Fatal(err)
	}
	return server
}

func postGoodreadsForm(t *testing.T, server *Server, handler http.HandlerFunc, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := authenticatedRequest(t, server, http.MethodPost, path, "reader", form)
	recorder := httptest.NewRecorder()
	server.Auth.RequireFull(handler).ServeHTTP(recorder, req)
	return recorder
}

func seedGoodreads(t *testing.T, server *Server, mode, profile string) {
	t.Helper()
	snapshot := connections.Snapshot{
		Shelves: []connections.Shelf{{Key: "read", Name: "Read"}, {Key: "fiction", Name: "Fiction"}},
		Items: []connections.Item{
			{ShelfKey: "read", ExternalID: "1", Title: "Test Book", Author: "Test Author"},
			{ShelfKey: "fiction", ExternalID: "1", Title: "Test Book", Author: "Test Author"},
		},
	}
	if err := connections.ReconcileImport("reader", "goodreads", snapshot, server.Users, server.DB,
		users.ConnectionImportSettings{Mode: mode, RemoteUserID: profile, SelectedShelves: []string{"read", "fiction"}}); err != nil {
		t.Fatal(err)
	}
}

func goodreadsLocalShelves(t *testing.T, server *Server) []index.Shelf {
	t.Helper()
	all, err := server.DB.ListShelves("reader")
	if err != nil {
		t.Fatal(err)
	}
	var result []index.Shelf
	for _, shelf := range all {
		if shelf.IsIntegration() && shelf.Provider == "goodreads" {
			result = append(result, shelf)
		}
	}
	return result
}

func TestGoodreadsDefaultsToCSV(t *testing.T) {
	server := newGoodreadsTestServer(t)
	for _, existing := range []bool{false, true} {
		if existing {
			if err := server.Users.SaveConnection("reader", "goodreads", "", true); err != nil {
				t.Fatal(err)
			}
		}
		req := authenticatedRequest(t, server, http.MethodGet, "/account/connections?provider=goodreads", "reader", nil)
		recorder := httptest.NewRecorder()
		server.Auth.RequireFull(http.HandlerFunc(server.AccountConnections)).ServeHTTP(recorder, req)
		body := recorder.Body.String()
		if recorder.Code != 200 || !strings.Contains(body, `value="csv" selected`) || !strings.Contains(body, `type="file"`) {
			t.Fatalf("CSV is not the default (existing=%v): %d %s", existing, recorder.Code, body)
		}
	}
}

func TestGoodreadsModeRejectsInvalidModeWithoutChangingData(t *testing.T) {
	server := newGoodreadsTestServer(t)
	seedGoodreads(t, server, "csv", "")
	before, _ := server.Users.ConnectionShelves("reader", "goodreads")
	for _, mode := range []string{"", "unknown", "CSV", "../../", "csv"} {
		recorder := postGoodreadsForm(t, server, server.AccountGoodreadsMode, "/account/connections/goodreads/mode", url.Values{"mode": {mode}})
		wantStatus := http.StatusBadRequest
		if mode == "csv" {
			wantStatus = http.StatusSeeOther
		}
		if recorder.Code != wantStatus {
			t.Fatalf("mode %q status %d, want %d", mode, recorder.Code, wantStatus)
		}
		after, _ := server.Users.ConnectionShelves("reader", "goodreads")
		if !reflect.DeepEqual(before, after) {
			t.Fatal("mode choice modified shelves")
		}
	}
}

func TestGoodreadsModeRequiresCSRF(t *testing.T) {
	server := newGoodreadsTestServer(t)
	req := authenticatedRequest(t, server, http.MethodPost, "/account/connections/goodreads/mode", "reader", url.Values{"mode": {"csv"}})
	recorder := httptest.NewRecorder()
	server.Auth.RequireFull(server.Auth.RequireCSRF(http.HandlerFunc(server.AccountGoodreadsMode))).ServeHTTP(recorder, req)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("mode change accepted without CSRF: %d", recorder.Code)
	}
}
