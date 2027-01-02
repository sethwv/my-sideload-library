package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sethwv/my-sideload-library/internal/connections"
	"github.com/sethwv/my-sideload-library/internal/connections/goodreadsapi"
)

type testShelfSource struct {
	discover func(context.Context, string) ([]connections.Shelf, error)
	fetch    func(context.Context, string, []string) (connections.Snapshot, error)
}

func (f testShelfSource) Discover(ctx context.Context, profile string) ([]connections.Shelf, error) {
	return f.discover(ctx, profile)
}

func (f testShelfSource) Fetch(ctx context.Context, profile string, selected []string) (connections.Snapshot, error) {
	return f.fetch(ctx, profile, selected)
}

func TestGoodreadsAPIModePersistsWithoutChangingImport(t *testing.T) {
	server := newGoodreadsTestServer(t)
	seedGoodreads(t, server, "csv", "")
	before, _ := server.Users.ConnectionShelves("reader", "goodreads")
	recorder := postGoodreadsForm(t, server, server.AccountGoodreadsMode, "/account/connections/goodreads/mode", url.Values{"mode": {"api"}})
	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("mode selection: %d", recorder.Code)
	}
	after, _ := server.Users.ConnectionShelves("reader", "goodreads")
	if !reflect.DeepEqual(before, after) {
		t.Fatal("mode selection changed import")
	}
	req := authenticatedRequest(t, server, http.MethodGet, "/account/connections", "reader", nil)
	recorder = httptest.NewRecorder()
	server.Auth.RequireFull(http.HandlerFunc(server.AccountConnections)).ServeHTTP(recorder, req)
	body := recorder.Body.String()
	for _, want := range []string{`value="api" selected`, "API (Experimental)", "public shelves only", "Discover shelves", "Currently imported shelves", "Read (1 books)"} {
		if recorder.Code != 200 || !strings.Contains(body, want) {
			t.Fatalf("API UI missing %q: %d %s", want, recorder.Code, body)
		}
	}
	for _, forbidden := range []string{"Dalvik", "Chaptarr", "shelf/list.xml", "review/list.xml"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("user-facing output contains internal detail %q", forbidden)
		}
	}
}

func TestGoodreadsAPIDiscoveryDoesNotReplaceStoredSnapshot(t *testing.T) {
	server := newGoodreadsTestServer(t)
	seedGoodreads(t, server, "api", "12345")
	before, _ := server.Users.ConnectionShelves("reader", "goodreads")
	server.GoodreadsAPI = testShelfSource{discover: func(_ context.Context, profile string) ([]connections.Shelf, error) {
		if profile != "67890" {
			t.Errorf("profile was not normalized: %q", profile)
		}
		return []connections.Shelf{{Key: "to-read", Name: "to-read"}}, nil
	}}
	recorder := postGoodreadsForm(t, server, server.AccountGoodreadsAPIDiscover, "/account/connections/goodreads/api/discover",
		url.Values{"profile": {"https://www.goodreads.com/user/show/67890-reader"}})
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `name="replace_profile"`) || !strings.Contains(recorder.Body.String(), `value="67890"`) {
		t.Fatalf("discovery: %d %s", recorder.Code, recorder.Body.String())
	}
	after, _ := server.Users.ConnectionShelves("reader", "goodreads")
	stored, _ := server.Users.ListConnections("reader")
	if !reflect.DeepEqual(before, after) || stored[0].RemoteUserID != "12345" {
		t.Fatal("discovery modified the previous library")
	}
}

func TestGoodreadsAPICompleteSyncPreservesUnrefreshedItems(t *testing.T) {
	server := newGoodreadsTestServer(t)
	seedGoodreads(t, server, "api", "12345")
	server.GoodreadsAPI = testShelfSource{fetch: func(_ context.Context, profile string, selected []string) (connections.Snapshot, error) {
		if profile != "12345" || !reflect.DeepEqual(selected, []string{"read"}) {
			t.Errorf("unexpected selection: %q %+v", profile, selected)
		}
		return connections.Snapshot{
			Shelves: []connections.Shelf{{Key: "read", Name: "read"}, {Key: "fiction", Name: "fiction"}, {Key: "empty", Name: "empty"}},
			Items:   []connections.Item{{ShelfKey: "read", ExternalID: "2", Title: "New Book", Author: "New Author"}},
		}, nil
	}}
	recorder := postGoodreadsForm(t, server, server.AccountGoodreadsAPISync, "/account/connections/goodreads/api/sync",
		url.Values{"profile": {"12345"}, "shelves": {"read"}})
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "Goodreads shelves synced") {
		t.Fatalf("sync: %d %s", recorder.Code, recorder.Body.String())
	}
	refreshed, _ := server.Users.ConnectionItems("reader", "goodreads", "read")
	preserved, _ := server.Users.ConnectionItems("reader", "goodreads", "fiction")
	shelves, _ := server.Users.ConnectionShelves("reader", "goodreads")
	selected := map[string]bool{}
	for _, shelf := range shelves {
		selected[shelf.RemoteKey] = shelf.Selected
	}
	if len(refreshed) != 1 || refreshed[0].ExternalID != "2" || len(preserved) != 1 || preserved[0].ExternalID != "1" || !selected["read"] || selected["fiction"] {
		t.Fatalf("incorrect scoped replacement: %+v %+v %+v", refreshed, preserved, selected)
	}
	local := goodreadsLocalShelves(t, server)
	if len(local) != 1 || local[0].RemoteKey != "read" {
		t.Fatalf("incorrect selected local shelves: %+v", local)
	}
}

func TestGoodreadsAPIFailurePreservesSelectionsItemsAndLocalMemberships(t *testing.T) {
	server := newGoodreadsTestServer(t)
	bookID := addTestBook(t, server.DB)
	seedGoodreads(t, server, "api", "12345")
	for _, shelf := range goodreadsLocalShelves(t, server) {
		if _, err := server.DB.ReplaceIntegrationShelfBooks("reader", "goodreads", shelf.RemoteKey, shelf.Name, []int64{bookID}); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := server.Users.ConnectionShelves("reader", "goodreads")
	localBefore := goodreadsLocalShelves(t, server)
	server.GoodreadsAPI = testShelfSource{fetch: func(context.Context, string, []string) (connections.Snapshot, error) {
		return connections.Snapshot{Shelves: []connections.Shelf{{Key: "read", Name: "read"}}}, errors.New("private request URL with credential")
	}}
	recorder := postGoodreadsForm(t, server, server.AccountGoodreadsAPISync, "/account/connections/goodreads/api/sync",
		url.Values{"profile": {"12345"}, "shelves": {"read"}})
	after, _ := server.Users.ConnectionShelves("reader", "goodreads")
	localAfter := goodreadsLocalShelves(t, server)
	items, _ := server.Users.ConnectionItems("reader", "goodreads", "read")
	if recorder.Code != 200 || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(localBefore, localAfter) ||
		len(items) != 1 || items[0].ExternalID != "1" || strings.Contains(recorder.Body.String(), "private request") {
		t.Fatal("failed or partial API fetch changed data or exposed internal errors")
	}
	for _, shelf := range localAfter {
		ids, err := server.DB.ShelfBookIDs(shelf.ID)
		if err != nil || len(ids) != 1 {
			t.Fatalf("local book membership lost: %+v %v", ids, err)
		}
	}
}

func TestGoodreadsAPIProfileReplacementRequiresConfirmation(t *testing.T) {
	for _, previous := range []string{"", "12345"} {
		t.Run(previous, func(t *testing.T) {
			server := newGoodreadsTestServer(t)
			seedGoodreads(t, server, "api", previous)
			calls := 0
			server.GoodreadsAPI = testShelfSource{fetch: func(context.Context, string, []string) (connections.Snapshot, error) {
				calls++
				return connections.Snapshot{Shelves: []connections.Shelf{{Key: "read", Name: "read"}, {Key: "fiction", Name: "fiction"}}}, nil
			}}
			form := url.Values{"profile": {"67890"}, "shelves": {"read"}}
			recorder := postGoodreadsForm(t, server, server.AccountGoodreadsAPISync, "/account/connections/goodreads/api/sync", form)
			if recorder.Code != 200 || calls != 0 || !strings.Contains(recorder.Body.String(), "confirm replacement") {
				t.Fatal("different profile was imported without confirmation")
			}
			form.Set("replace_profile", "on")
			recorder = postGoodreadsForm(t, server, server.AccountGoodreadsAPISync, "/account/connections/goodreads/api/sync", form)
			books, _ := server.Users.ConnectionItems("reader", "goodreads", "fiction")
			stored, _ := server.Users.ListConnections("reader")
			if recorder.Code != 200 || calls != 1 || len(books) != 0 || stored[0].RemoteUserID != "67890" {
				t.Fatal("confirmed replacement retained the old profile's books")
			}
		})
	}
}

func TestGoodreadsCSVImportClearsPreviousAPIIdentity(t *testing.T) {
	server := newGoodreadsTestServer(t)
	seedGoodreads(t, server, "api", "12345")
	recorder := uploadGoodreadsCSV(t, server, "Book Id,Title,Exclusive Shelf,Bookshelves\n2,CSV Book,read,\n")
	stored, _ := server.Users.ListConnections("reader")
	if recorder.Code != 200 || stored[0].SourceMode != "csv" || stored[0].RemoteUserID != "" {
		t.Fatal("successful CSV import retained stale API identity")
	}
}

func TestGoodreadsAPIRejectsInvalidInputsBeforeFetching(t *testing.T) {
	server := newGoodreadsTestServer(t)
	calls := 0
	server.GoodreadsAPI = testShelfSource{discover: func(context.Context, string) ([]connections.Shelf, error) {
		calls++
		return nil, nil
	}}
	recorder := postGoodreadsForm(t, server, server.AccountGoodreadsAPIDiscover, "/account/connections/goodreads/api/discover", url.Values{"profile": {"12345"}})
	if recorder.Code != http.StatusConflict || calls != 0 {
		t.Fatal("API allowed without explicit mode selection")
	}
	if err := server.Users.SetConnectionMode("reader", "goodreads", "api"); err != nil {
		t.Fatal(err)
	}
	recorder = postGoodreadsForm(t, server, server.AccountGoodreadsAPIDiscover, "/account/connections/goodreads/api/discover", url.Values{"profile": {"https://evil.example/user/show/12345"}})
	if recorder.Code != 200 || calls != 0 {
		t.Fatal("API fetched an invalid user-supplied URL")
	}
}

func TestGoodreadsAPIRequiresCSRF(t *testing.T) {
	server := newGoodreadsTestServer(t)
	for path, handler := range map[string]http.HandlerFunc{
		"/account/connections/goodreads/api/discover": server.AccountGoodreadsAPIDiscover,
		"/account/connections/goodreads/api/sync":     server.AccountGoodreadsAPISync,
	} {
		req := authenticatedRequest(t, server, http.MethodPost, path, "reader", url.Values{"profile": {"12345"}})
		recorder := httptest.NewRecorder()
		server.Auth.RequireFull(server.Auth.RequireCSRF(handler)).ServeHTTP(recorder, req)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("%s accepted without CSRF: %d", path, recorder.Code)
		}
	}
}

func TestGoodreadsAPISyncCannotRecreateDisconnectedConnection(t *testing.T) {
	server := newGoodreadsTestServer(t)
	seedGoodreads(t, server, "api", "12345")
	started, release, synced, disconnected := make(chan struct{}), make(chan struct{}), make(chan int, 1), make(chan int, 1)
	server.GoodreadsAPI = testShelfSource{fetch: func(context.Context, string, []string) (connections.Snapshot, error) {
		close(started)
		<-release
		return connections.Snapshot{Shelves: []connections.Shelf{{Key: "read", Name: "read"}}}, nil
	}}
	req := authenticatedRequest(t, server, http.MethodPost, "/account/connections/goodreads/api/sync", "reader", url.Values{"profile": {"12345"}, "shelves": {"read"}})
	go func() {
		recorder := httptest.NewRecorder()
		server.Auth.RequireFull(http.HandlerFunc(server.AccountGoodreadsAPISync)).ServeHTTP(recorder, req)
		synced <- recorder.Code
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("sync never started")
	}
	reqDisconnect := authenticatedRequest(t, server, http.MethodPost, "/account/connections/goodreads/disconnect", "reader", nil)
	go func() {
		recorder := httptest.NewRecorder()
		server.Auth.RequireFull(http.HandlerFunc(server.AccountGoodreadsDisconnect)).ServeHTTP(recorder, reqDisconnect)
		disconnected <- recorder.Code
	}()
	close(release)
	if code := <-synced; code != 200 {
		t.Fatalf("sync failed: %d", code)
	}
	if code := <-disconnected; code != http.StatusSeeOther {
		t.Fatalf("disconnect failed: %d", code)
	}
	stored, _ := server.Users.ListConnections("reader")
	local := goodreadsLocalShelves(t, server)
	if len(stored) != 0 || len(local) != 0 {
		t.Fatal("sync resurrected a disconnected library")
	}
	recorder := postGoodreadsForm(t, server, server.AccountGoodreadsAPISync, "/account/connections/goodreads/api/sync", url.Values{"profile": {"12345"}})
	if recorder.Code != http.StatusConflict {
		t.Fatal("stale API form recreated disconnected connection")
	}
}

func TestGoodreadsSafeAPIError(t *testing.T) {
	if got := safeGoodreadsAPIError(&goodreadsapi.Error{Message: "Safe failure"}); got != "Safe failure" {
		t.Fatal("safe client failure was not shown")
	}
	if got := safeGoodreadsAPIError(errors.New("sensitive")); strings.Contains(got, "sensitive") {
		t.Fatal("raw error escaped")
	}
}
