package users

import (
	"path/filepath"
	"testing"
	"time"
)

func TestConnectionSourceSyncEligibility(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().Unix()
	for _, test := range []struct {
		username, provider, mode, profile        string
		selected, enabledUser, enabledConnection bool
		next                                     int64
	}{
		{"due", "goodreads", "api", "12345", true, true, true, 0},
		{"future", "goodreads", "api", "12345", true, true, true, now + 100},
		{"csv", "goodreads", "csv", "12345", true, true, true, 0},
		{"unconfigured", "goodreads", "api", "", true, true, true, 0},
		{"unselected", "goodreads", "api", "12345", false, true, true, 0},
		{"disabled-user", "goodreads", "api", "12345", true, false, true, 0},
		{"disabled-connection", "goodreads", "api", "12345", true, true, false, 0},
		{"other-provider", "other", "api", "12345", true, true, true, 0},
	} {
		if err := s.Create(test.username, "password", RoleMember, true, ""); err != nil {
			t.Fatal(err)
		}
		if !test.enabledUser {
			account, err := s.UserByUsername(test.username)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetEnabled(account.ID, false); err != nil {
				t.Fatal(err)
			}
		}
		selected := []string{}
		if test.selected {
			selected = append(selected, "read")
		}
		if err := s.ReplaceConnectionImport(test.username, test.provider, []ConnectionShelf{{RemoteKey: "read", Name: "Read"}}, nil,
			ConnectionImportSettings{Mode: test.mode, RemoteUserID: test.profile, SelectedShelves: selected}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveConnection(test.username, test.provider, "", test.enabledConnection); err != nil {
			t.Fatal(err)
		}
		if err := s.SetConnectionSyncResult(test.username, test.provider, true, test.next, ""); err != nil {
			t.Fatal(err)
		}
	}
	due, err := s.DueConnectionSources("goodreads", "api", now)
	if err != nil || len(due) != 1 || due[0].Username != "due" {
		t.Fatalf("incorrect due connections: %+v, %v", due, err)
	}
	next, err := s.NextConnectionSourceSyncAt("goodreads", "api")
	if err != nil || next != 1 {
		t.Fatalf("immediately due source was treated as unscheduled: %d, %v", next, err)
	}
	for _, identity := range []SourceSyncConnection{{Username: "due", RemoteUserID: "12345"}, {Username: "due", RemoteUserID: "999"}, {Username: "csv", RemoteUserID: "12345"}} {
		eligible, err := s.ConnectionSourceDue("goodreads", "api", identity, now)
		if err != nil || eligible != (identity.Username == "due" && identity.RemoteUserID == "12345") {
			t.Fatalf("stale identity eligibility: %+v, %v, %v", identity, eligible, err)
		}
	}
	if err := s.SetConnectionSyncResult("due", "goodreads", true, now+200, ""); err != nil {
		t.Fatal(err)
	}
	next, _ = s.NextConnectionSourceSyncAt("goodreads", "api")
	if next != now+100 {
		t.Fatalf("next refresh is not the earliest eligible source: %d", next)
	}
}

func TestConnectionSourceSyncScheduleSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create("reader", "password", RoleMember, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceConnectionImport("reader", "goodreads", []ConnectionShelf{{RemoteKey: "read", Name: "Read"}}, nil,
		ConnectionImportSettings{Mode: "api", RemoteUserID: "12345", SelectedShelves: []string{"read"}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(24 * time.Hour).Unix()
	if err := store.SetConnectionSyncResult("reader", "goodreads", true, deadline, ""); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	next, err := store.NextConnectionSourceSyncAt("goodreads", "api")
	if err != nil || next != deadline {
		t.Fatalf("restart lost due time: %d, %v", next, err)
	}
	due, err := store.DueConnectionSources("goodreads", "api", deadline-1)
	if err != nil || len(due) != 0 {
		t.Fatal("restart caused an early duplicate sync")
	}
	due, err = store.DueConnectionSources("goodreads", "api", deadline)
	if err != nil || len(due) != 1 {
		t.Fatal("persisted refresh did not become due")
	}
	if err := store.SetConnectionMode("reader", "goodreads", "csv"); err != nil {
		t.Fatal(err)
	}
	next, err = store.NextConnectionSourceSyncAt("goodreads", "api")
	if err != nil || next != 0 {
		t.Fatal("switching to CSV did not stop automatic API refresh")
	}
}
