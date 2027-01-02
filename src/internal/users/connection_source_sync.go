package users

import "database/sql"

type SourceSyncConnection struct {
	Username     string
	RemoteUserID string
}

const eligibleSourceConnections = ` FROM user_connections uc JOIN users u ON u.id = uc.user_id
	WHERE uc.provider = ? AND uc.source_mode = ? AND uc.enabled = 1 AND u.enabled = 1 AND uc.remote_user_id != ''
	AND EXISTS (SELECT 1 FROM connection_shelves cs WHERE cs.user_id = uc.user_id AND cs.provider = uc.provider AND cs.selected = 1)`

// DueConnectionSources returns configured, selected source connections, not
// accounts that merely selected a mode or have been disabled.
func (s *Store) DueConnectionSources(provider, mode string, now int64) ([]SourceSyncConnection, error) {
	rows, err := s.sql.Query(`SELECT u.username, uc.remote_user_id`+eligibleSourceConnections+
		` AND uc.next_attempt_at <= ? ORDER BY uc.next_attempt_at, u.username`, provider, mode, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []SourceSyncConnection
	for rows.Next() {
		var connection SourceSyncConnection
		if err := rows.Scan(&connection.Username, &connection.RemoteUserID); err != nil {
			return nil, err
		}
		result = append(result, connection)
	}
	return result, rows.Err()
}

func (s *Store) NextConnectionSourceSyncAt(provider, mode string) (int64, error) {
	var next sql.NullInt64
	// Zero means unscheduled to callers. Map an immediately due timestamp to
	// one so a restart between importing and saving sync status is recoverable.
	err := s.sql.QueryRow(`SELECT MIN(MAX(uc.next_attempt_at, 1))`+eligibleSourceConnections, provider, mode).Scan(&next)
	if err != nil || !next.Valid {
		return 0, err
	}
	return next.Int64, nil
}

// ConnectionSourceDue revalidates a queued identity immediately before fetching.
func (s *Store) ConnectionSourceDue(provider, mode string, connection SourceSyncConnection, now int64) (bool, error) {
	var due bool
	err := s.sql.QueryRow(`SELECT EXISTS (SELECT 1`+eligibleSourceConnections+
		` AND u.username = ? AND uc.remote_user_id = ? AND uc.next_attempt_at <= ?)`,
		provider, mode, connection.Username, connection.RemoteUserID, now).Scan(&due)
	return due, err
}
