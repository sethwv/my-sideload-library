package users

import (
	"database/sql"
	"fmt"
	"time"
)

// ConnectionImportSettings accompanies a complete import. A nil SelectedShelves
// preserves existing selections; an empty, non-nil slice clears them.
type ConnectionImportSettings struct {
	Mode            string
	RemoteUserID    string
	SelectedShelves []string
}

// SetConnectionMode changes presentation only. It never enables a connection,
// changes its last imported identity, or alters its imported data.
func (s *Store) SetConnectionMode(username, provider, mode string) error {
	if provider == "" || mode == "" {
		return fmt.Errorf("provider and source mode are required")
	}
	userID, err := s.connectionUserID(username)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	_, err = s.sql.Exec(`INSERT INTO user_connections (user_id, provider, source_mode, enabled, created_at, updated_at)
		VALUES (?, ?, ?, 0, ?, ?) ON CONFLICT(user_id, provider) DO UPDATE SET source_mode = excluded.source_mode, updated_at = excluded.updated_at`,
		userID, provider, mode, now, now)
	return err
}

// ReplaceConnectionImport commits source identity, selections, and a complete
// snapshot together. Callers must finish fetching and validating before calling.
func (s *Store) ReplaceConnectionImport(username, provider string, shelves []ConnectionShelf, items []ConnectionItem, settings ConnectionImportSettings) error {
	return s.replaceConnectionSnapshot(username, provider, shelves, items, &settings)
}

func saveConnectionImport(tx *sql.Tx, userID int64, provider string, settings ConnectionImportSettings) error {
	if settings.Mode == "" {
		return fmt.Errorf("source mode is required")
	}
	now := time.Now().Unix()
	_, err := tx.Exec(`INSERT INTO user_connections (user_id, provider, source_mode, remote_user_id, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, 1, ?, ?) ON CONFLICT(user_id, provider) DO UPDATE SET source_mode = excluded.source_mode,
		remote_user_id = excluded.remote_user_id, enabled = 1, updated_at = excluded.updated_at`,
		userID, provider, settings.Mode, settings.RemoteUserID, now, now)
	return err
}
