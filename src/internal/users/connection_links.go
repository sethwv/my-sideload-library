package users

// RepairConnectionBookLinks repairs known replacements and makes genuinely
// missing books eligible for normal matching again. Provider metadata is kept.
func (s *Store) RepairConnectionBookLinks(live map[int64]bool, replacements map[int64]int64) error {
	tx, err := s.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT DISTINCT local_book_id FROM connection_items WHERE local_book_id != 0`)
	if err != nil {
		return err
	}
	var missing []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if !live[id] {
			missing = append(missing, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, old := range missing {
		next := old
		seen := make(map[int64]bool)
		for !live[next] && replacements[next] != 0 && !seen[next] {
			seen[next] = true
			next = replacements[next]
		}
		if !live[next] {
			next = 0
		}
		if _, err := tx.Exec(`UPDATE connection_items SET local_book_id = ? WHERE local_book_id = ?`, next, old); err != nil {
			return err
		}
	}
	return tx.Commit()
}
