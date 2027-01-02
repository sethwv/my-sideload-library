package users

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestConnectionModePreservesImportedDataAndIdentity(t *testing.T) {
	s := openTestStore(t)
	if err := s.Create("reader", "password", RoleMember, true, ""); err != nil {
		t.Fatal(err)
	}
	shelves := []ConnectionShelf{{RemoteKey: "read", Name: "Read"}}
	items := []ConnectionItem{{RemoteShelfKey: "read", ExternalID: "1", Title: "Book"}}
	settings := ConnectionImportSettings{Mode: "api", RemoteUserID: "12345", SelectedShelves: []string{"read"}}
	if err := s.ReplaceConnectionImport("reader", "goodreads", shelves, items, settings); err != nil {
		t.Fatal(err)
	}
	before, _ := s.ConnectionShelves("reader", "goodreads")
	for _, mode := range []string{"csv", "api"} {
		if err := s.SetConnectionMode("reader", "goodreads", mode); err != nil {
			t.Fatal(err)
		}
		connections, err := s.ListConnections("reader")
		if err != nil || len(connections) != 1 || connections[0].SourceMode != mode || connections[0].RemoteUserID != "12345" || !connections[0].Enabled {
			t.Fatalf("settings changed imported identity: %+v, %v", connections, err)
		}
		after, _ := s.ConnectionShelves("reader", "goodreads")
		got, _ := s.ConnectionItems("reader", "goodreads", "read")
		if !reflect.DeepEqual(before, after) || len(got) != 1 || got[0].ExternalID != "1" {
			t.Fatal("mode change modified stored contents or selections")
		}
	}
	if err := s.DeleteConnection("reader", "goodreads"); err != nil {
		t.Fatal(err)
	}
	connections, _ := s.ListConnections("reader")
	if len(connections) != 0 {
		t.Fatal("disconnect retained source settings")
	}
}

func TestModeOnlyConnectionIsNotEnabled(t *testing.T) {
	s := openTestStore(t)
	if err := s.Create("reader", "password", RoleMember, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetConnectionMode("reader", "goodreads", "api"); err != nil {
		t.Fatal(err)
	}
	connections, _ := s.ListConnections("reader")
	if len(connections) != 1 || connections[0].Enabled || connections[0].RemoteUserID != "" {
		t.Fatalf("mode choice falsely connected an account: %+v", connections)
	}
}

func TestCompleteImportRollsBackSettingsAndSelectionsOnFailure(t *testing.T) {
	s := openTestStore(t)
	if err := s.Create("reader", "password", RoleMember, true, ""); err != nil {
		t.Fatal(err)
	}
	shelves := []ConnectionShelf{{RemoteKey: "read", Name: "Read"}}
	items := []ConnectionItem{{RemoteShelfKey: "read", ExternalID: "1", Title: "Book"}}
	if err := s.ReplaceConnectionImport("reader", "goodreads", shelves, items, ConnectionImportSettings{Mode: "csv", SelectedShelves: []string{"read"}}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		items    []ConnectionItem
		selected []string
	}{
		{[]ConnectionItem{{RemoteShelfKey: "unknown", ExternalID: "2", Title: "Invalid"}}, []string{}},
		{items, []string{"unknown"}},
		{append(items, items[0]), []string{}},
	} {
		err := s.ReplaceConnectionImport("reader", "goodreads", shelves, bad.items,
			ConnectionImportSettings{Mode: "api", RemoteUserID: "999", SelectedShelves: bad.selected})
		if err == nil {
			t.Fatal("invalid import accepted")
		}
		connections, _ := s.ListConnections("reader")
		gotShelves, _ := s.ConnectionShelves("reader", "goodreads")
		gotItems, _ := s.ConnectionItems("reader", "goodreads", "read")
		if connections[0].SourceMode != "csv" || connections[0].RemoteUserID != "" ||
			len(gotShelves) != 1 || !gotShelves[0].Selected || len(gotItems) != 1 || gotItems[0].ExternalID != "1" {
			t.Fatal("failed import was not rolled back")
		}
	}
	// CSV imports preserve selections and clear the previous API profile.
	if err := s.ReplaceConnectionImport("reader", "goodreads", shelves, items, ConnectionImportSettings{Mode: "csv"}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ConnectionShelves("reader", "goodreads")
	if !got[0].Selected {
		t.Fatal("nil selection did not preserve existing selection")
	}
	if err := s.ReplaceConnectionImport("reader", "goodreads", shelves, items, ConnectionImportSettings{Mode: "api", SelectedShelves: []string{}}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ConnectionShelves("reader", "goodreads")
	if got[0].Selected {
		t.Fatal("empty selection did not clear existing selection")
	}
}

func TestSourceSettingsMigrationPreservesExistingConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Create("reader", "password", RoleMember, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveConnection("reader", "goodreads", "", true); err != nil {
		t.Fatal(err)
	}
	if err := goose.Down(s.sql, "migrations"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	connections, err := s.ListConnections("reader")
	if err != nil || len(connections) != 1 || !connections[0].Enabled || connections[0].SourceMode != "" || connections[0].RemoteUserID != "" {
		t.Fatalf("migration changed existing connection: %+v, %v", connections, err)
	}
	if err := s.SetConnectionMode("reader", "goodreads", "api"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	connections, err = s.ListConnections("reader")
	if err != nil || connections[0].SourceMode != "api" {
		t.Fatal("source mode did not persist across restart")
	}
}
