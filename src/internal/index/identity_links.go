package index

// LibraryIdentityLinks returns a snapshot for reconciling cross-database
// connection references. Only archived, unambiguously recovered mappings count.
func (d *DB) LibraryIdentityLinks() (map[int64]bool, map[int64]int64, error) {
	live := make(map[int64]bool)
	rows, err := d.sql.Query(`SELECT id FROM books`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, nil, err
		}
		live[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	replacements := make(map[int64]int64)
	rows, err = d.sql.Query(`SELECT original_book_id, MIN(recovered_book_id) FROM library_recovery
		WHERE recovered_book_id IS NOT NULL GROUP BY original_book_id HAVING MIN(recovered_book_id) = MAX(recovered_book_id)`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var old, next int64
		if err := rows.Scan(&old, &next); err != nil {
			rows.Close()
			return nil, nil, err
		}
		replacements[old] = next
	}
	err = rows.Err()
	rows.Close()
	return live, replacements, err
}
