package connections

import (
	"strings"

	"github.com/sethwv/my-sideload-library/internal/index"
	"github.com/sethwv/my-sideload-library/internal/users"
)

// Reconcile persists a successful source snapshot, retains unmatched items as
// ghosts, and replaces memberships only for shelves the user selected.
func Reconcile(username, provider string, snapshot Snapshot, store *users.Store, db *index.DB) error {
	return reconcile(username, provider, snapshot, store, db, nil)
}

// ReconcileImport also commits import settings and selections with the snapshot.
func ReconcileImport(username, provider string, snapshot Snapshot, store *users.Store, db *index.DB, settings users.ConnectionImportSettings) error {
	return reconcile(username, provider, snapshot, store, db, &settings)
}

func reconcile(username, provider string, snapshot Snapshot, store *users.Store, db *index.DB, settings *users.ConnectionImportSettings) error {
	shelves := make([]users.ConnectionShelf, len(snapshot.Shelves))
	present := make(map[string]bool, len(snapshot.Shelves))
	for i, shelf := range snapshot.Shelves {
		shelves[i] = users.ConnectionShelf{RemoteKey: shelf.Key, Name: shelf.Name}
		present[shelf.Key] = true
	}
	items := make([]users.ConnectionItem, len(snapshot.Items))
	for i, item := range snapshot.Items {
		items[i] = users.ConnectionItem{RemoteShelfKey: item.ShelfKey, ExternalID: item.ExternalID, Title: item.Title, Author: item.Author, ISBN: item.ISBN, AddedAt: item.AddedAt, SourcePosition: item.Position}
	}
	var err error
	if settings == nil {
		err = store.ReplaceConnectionSnapshot(username, provider, shelves, items)
	} else {
		err = store.ReplaceConnectionImport(username, provider, shelves, items, *settings)
	}
	if err != nil {
		return err
	}
	// Inspect actual index shelves so reapplying after a cross-database failure
	// also removes stale memberships from a previous attempt.
	existing, err := db.ListShelves(username)
	if err != nil {
		return err
	}
	for _, shelf := range existing {
		if shelf.IsIntegration() && shelf.Provider == provider && !present[shelf.RemoteKey] {
			if err := db.DeleteIntegrationShelf(username, provider, shelf.RemoteKey); err != nil {
				return err
			}
		}
	}
	selected, err := store.ConnectionShelves(username, provider)
	if err != nil {
		return err
	}
	for _, shelf := range selected {
		if !shelf.Selected {
			if err := db.DeleteIntegrationShelf(username, provider, shelf.RemoteKey); err != nil {
				return err
			}
			continue
		}
		shelfItems, err := store.ConnectionItems(username, provider, shelf.RemoteKey)
		if err != nil {
			return err
		}
		bookIDs := make([]int64, 0, len(shelfItems))
		for _, item := range shelfItems {
			bookID, err := db.FindConnectionBook(provider, item.ExternalID, item.ISBN, item.Title, item.Author)
			if err != nil {
				return err
			}
			if err := store.SetConnectionItemMatch(username, provider, shelf.RemoteKey, item.ExternalID, bookID); err != nil {
				return err
			}
			if bookID != 0 {
				bookIDs = append(bookIDs, bookID)
			}
		}
		if _, err := db.ReplaceIntegrationShelfBooks(username, provider, shelf.RemoteKey, IntegrationShelfName(provider, shelf.Name), bookIDs); err != nil {
			return err
		}
	}
	return nil
}

// IntegrationShelfName provides a consistent, recognizable provider prefix
// wherever an integration shelf is refreshed.
func IntegrationShelfName(provider, name string) string {
	providerName := provider
	switch provider {
	case "goodreads":
		providerName = "Goodreads"
	case "hardcover":
		providerName = "Hardcover"
	}
	return strings.TrimSpace(providerName + ": " + name)
}
