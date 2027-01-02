package connections

import (
	"path/filepath"
	"testing"

	"github.com/sethwv/my-sideload-library/internal/index"
	"github.com/sethwv/my-sideload-library/internal/users"
)

func TestIntegrationShelfName(t *testing.T) {
	for _, test := range []struct {
		provider string
		name     string
		want     string
	}{
		{"goodreads", "to-read", "Goodreads: to-read"},
		{"hardcover", "Read", "Hardcover: Read"},
	} {
		if got := IntegrationShelfName(test.provider, test.name); got != test.want {
			t.Errorf("IntegrationShelfName(%q, %q) = %q, want %q", test.provider, test.name, got, test.want)
		}
	}
}

func TestReconcileImportRecoversAfterIndexFailure(t *testing.T) {
	root := t.TempDir()
	store, err := users.Open(filepath.Join(root, "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Create("reader", "password", users.RoleMember, true, ""); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(root, "index.db")
	db, err := index.Open(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	initial := Snapshot{Shelves: []Shelf{{Key: "read", Name: "Read"}, {Key: "removed", Name: "Removed"}}}
	settings := users.ConnectionImportSettings{Mode: "csv", SelectedShelves: []string{"read", "removed"}}
	if err := ReconcileImport("reader", "goodreads", initial, store, db, settings); err != nil {
		t.Fatal(err)
	}
	db.Close()
	next := Snapshot{Shelves: []Shelf{{Key: "read", Name: "Read"}}}
	settings.SelectedShelves = []string{"read"}
	if err := ReconcileImport("reader", "goodreads", next, store, db, settings); err == nil {
		t.Fatal("closed index did not report an application failure")
	}
	// The users DB has already committed, so looking only at its previous
	// snapshot on retry would miss the stale index shelf.
	db, err = index.Open(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Reconcile("reader", "goodreads", next, store, db); err != nil {
		t.Fatal(err)
	}
	shelves, err := db.ListShelves("reader")
	if err != nil || len(shelves) != 1 || shelves[0].RemoteKey != "read" {
		t.Fatalf("retry did not repair stale index memberships: %+v, %v", shelves, err)
	}
}
