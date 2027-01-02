package web

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sethwv/my-sideload-library/internal/connections"
	"github.com/sethwv/my-sideload-library/internal/users"
)

func addGoodreadsRefreshAccount(t *testing.T, server *Server, username, profile string) {
	t.Helper()
	if err := server.Users.Create(username, "password", users.RoleMember, true, ""); err != nil {
		t.Fatal(err)
	}
	snapshot := connections.Snapshot{
		Shelves: []connections.Shelf{{Key: "read", Name: "Read"}, {Key: "fiction", Name: "Fiction"}},
		Items: []connections.Item{
			{ShelfKey: "read", ExternalID: "1", Title: "Original"},
			{ShelfKey: "fiction", ExternalID: "1", Title: "Unrefreshed"},
		},
	}
	if err := connections.ReconcileImport(username, "goodreads", snapshot, server.Users, server.DB,
		users.ConnectionImportSettings{Mode: "api", RemoteUserID: profile, SelectedShelves: []string{"read"}}); err != nil {
		t.Fatal(err)
	}
}

func TestGoodreadsAPIRefreshSchedulesDailyAndHourlyRetry(t *testing.T) {
	server := newAccountTestServer(t)
	addGoodreadsRefreshAccount(t, server, "bad", "12345")
	addGoodreadsRefreshAccount(t, server, "good", "67890")
	calls := 0
	server.GoodreadsAPI = testShelfSource{fetch: func(_ context.Context, profile string, selected []string) (connections.Snapshot, error) {
		calls++
		if !reflect.DeepEqual(selected, []string{"read"}) {
			t.Errorf("automatic refresh did not use saved selections: %+v", selected)
		}
		if profile == "12345" {
			return connections.Snapshot{Shelves: []connections.Shelf{{Key: "read", Name: "Read"}}}, errors.New("private remote request details")
		}
		return connections.Snapshot{
			Shelves: []connections.Shelf{{Key: "read", Name: "Read"}, {Key: "fiction", Name: "Fiction"}},
			Items:   []connections.Item{{ShelfKey: "read", ExternalID: "2", Title: "Refreshed"}},
		}, nil
	}}
	before := time.Now().Unix()
	if err := server.RunGoodreadsAPIShelfSync(context.Background()); err == nil || !strings.Contains(err.Error(), "1 Goodreads connection") {
		t.Fatalf("worker did not continue after one account failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("worker processed %d accounts, want 2", calls)
	}
	for _, username := range []string{"bad", "good"} {
		stored, err := server.Users.ListConnections(username)
		if err != nil || len(stored) != 1 {
			t.Fatal(err)
		}
		connection := stored[0]
		delay := int64(goodreadsAPISyncInterval / time.Second)
		wantID := "2"
		if username == "bad" {
			delay = int64(goodreadsAPIRetryDelay / time.Second)
			wantID = "1"
			if connection.LastError == "" || strings.Contains(connection.LastError, "private") || connection.LastSuccessAt != 0 {
				t.Fatal("failed refresh recorded unsafe or successful status")
			}
		} else if connection.LastError != "" || connection.LastSuccessAt == 0 {
			t.Fatal("successful refresh did not save success status")
		}
		if connection.NextAttemptAt < before+delay || connection.NextAttemptAt > time.Now().Unix()+delay {
			t.Fatalf("%s has wrong next attempt: %d", username, connection.NextAttemptAt)
		}
		books, _ := server.Users.ConnectionItems(username, "goodreads", "read")
		unrefreshed, _ := server.Users.ConnectionItems(username, "goodreads", "fiction")
		if len(books) != 1 || books[0].ExternalID != wantID || len(unrefreshed) != 1 || unrefreshed[0].ExternalID != "1" {
			t.Fatal("background refresh lost stored contents")
		}
	}
	if err := server.RunGoodreadsAPIShelfSync(context.Background()); err != nil || calls != 2 {
		t.Fatal("worker refreshed accounts before their persisted deadlines")
	}
}

func TestGoodreadsAPIQueuedRefreshRevalidatesCurrentSettings(t *testing.T) {
	for _, change := range []string{"csv", "disconnect", "new-profile", "deselected", "disabled", "manual-sync"} {
		t.Run(change, func(t *testing.T) {
			server := newAccountTestServer(t)
			addGoodreadsRefreshAccount(t, server, "reader", "12345")
			due := users.SourceSyncConnection{Username: "reader", RemoteUserID: "12345"}
			var err error
			switch change {
			case "csv":
				err = server.Users.SetConnectionMode("reader", "goodreads", "csv")
			case "disconnect":
				err = server.Users.DeleteConnection("reader", "goodreads")
			case "new-profile":
				err = server.Users.ReplaceConnectionImport("reader", "goodreads", []users.ConnectionShelf{{RemoteKey: "read", Name: "Read"}}, nil,
					users.ConnectionImportSettings{Mode: "api", RemoteUserID: "67890", SelectedShelves: []string{"read"}})
			case "deselected":
				err = server.Users.SetConnectionShelfSelection("reader", "goodreads", "read", false)
			case "disabled":
				err = server.Users.SaveConnection("reader", "goodreads", "", false)
			case "manual-sync":
				err = server.Users.SetConnectionSyncResult("reader", "goodreads", true, time.Now().Add(goodreadsAPISyncInterval).Unix(), "")
			}
			if err != nil {
				t.Fatal(err)
			}
			server.GoodreadsAPI = testShelfSource{fetch: func(context.Context, string, []string) (connections.Snapshot, error) {
				t.Error("stale queued refresh contacted Goodreads")
				return connections.Snapshot{}, errors.New("unexpected fetch")
			}}
			if err := server.refreshGoodreadsAPIConnection(context.Background(), due); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGoodreadsAPIRefreshQueueDeduplicatesAndExcludesCSV(t *testing.T) {
	for _, mode := range []string{"api", "csv"} {
		t.Run(mode, func(t *testing.T) {
			server := newAccountTestServer(t)
			addGoodreadsRefreshAccount(t, server, "reader", "12345")
			if err := server.Users.SetConnectionMode("reader", "goodreads", mode); err != nil {
				t.Fatal(err)
			}
			addTestTaskManager(t, server)
			server.RegisterGoodreadsAPITasks(server.Tasks)
			for i := 0; i < 2; i++ {
				if err := server.queueDueGoodreadsAPIRefresh(time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			history, err := server.Tasks.History(10)
			want := 0
			if mode == "api" {
				want = 1
			}
			if err != nil || len(history) != want {
				t.Fatalf("queue history: %+v, %v", history, err)
			}
			if len(history) > 0 && history[0].TaskKey != goodreadsAPISyncTask {
				t.Fatal("wrong refresh task was queued")
			}
		})
	}
}

func TestGoodreadsAPIRefreshCancellationDoesNotFetch(t *testing.T) {
	server := newAccountTestServer(t)
	addGoodreadsRefreshAccount(t, server, "reader", "12345")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	server.GoodreadsAPI = testShelfSource{fetch: func(context.Context, string, []string) (connections.Snapshot, error) {
		t.Error("cancelled worker contacted Goodreads")
		return connections.Snapshot{}, errors.New("unexpected fetch")
	}}
	if err := server.RunGoodreadsAPIShelfSync(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled worker returned %v", err)
	}
	server.RunGoodreadsAPIShelfSyncScheduler(ctx)
}
