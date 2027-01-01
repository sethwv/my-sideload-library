package debugapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/ext/serdes"
	modernc "modernc.org/sqlite"
)

var databases = map[string]bool{"index": true, "users": true, "tasks": true}

var safeFunctions = func() map[string]bool {
	names := strings.Fields("abs avg coalesce count date datetime ifnull instr length like lower ltrim max min nullif printf quote replace round rtrim strftime substr substring sum time total trim typeof unicode upper")
	m := make(map[string]bool, len(names))
	for _, name := range names {
		m[name] = true
	}
	return m
}()

type queryRequest struct {
	Database string            `json:"database"`
	SQL      string            `json:"sql"`
	Params   []json.RawMessage `json:"params"`
}

type queryResult struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

func includes(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// schema reads exclusion metadata from the same database migrations that
// define its columns. Normal new columns are visible unless explicitly
// excluded in the migration that introduces them.
func schema(db *sqlite.Conn) (map[string][]string, error) {
	excluded := map[string]map[string]bool{}
	stmt, _, err := db.Prepare("SELECT table_name, column_name FROM sensitive_columns")
	if err != nil {
		return nil, err
	}
	count := 0
	for stmt.Step() {
		table, column := strings.ToLower(stmt.ColumnText(0)), strings.ToLower(stmt.ColumnText(1))
		if excluded[table] == nil {
			excluded[table] = map[string]bool{}
		}
		excluded[table][column] = true
		count++
	}
	err = stmt.Err()
	stmt.Close()
	if err != nil || count == 0 {
		return nil, errors.New("debug exclusion policy unavailable")
	}
	stmt, _, err = db.Prepare("SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'table'")
	if err != nil {
		return nil, err
	}
	var tables []string
	for stmt.Step() {
		table := stmt.ColumnText(0)
		name := strings.ToLower(table)
		if !strings.HasPrefix(name, "sqlite_") && name != "sensitive_columns" && name != "goose_db_version" && !excluded[name]["*"] {
			tables = append(tables, table)
		}
	}
	err = stmt.Err()
	stmt.Close()
	if err != nil {
		return nil, err
	}
	result := make(map[string][]string, len(tables))
	for _, table := range tables {
		stmt, _, err = db.Prepare("SELECT name, hidden FROM pragma_table_xinfo(?)")
		if err != nil {
			return nil, err
		}
		if err := stmt.BindText(1, table); err != nil {
			stmt.Close()
			return nil, err
		}
		columns := []string{}
		for stmt.Step() {
			column := stmt.ColumnText(0)
			if stmt.ColumnInt(1) == 0 && !excluded[strings.ToLower(table)][strings.ToLower(column)] {
				columns = append(columns, column)
			}
		}
		err = stmt.Err()
		stmt.Close()
		if err != nil {
			return nil, err
		}
		result[table] = columns
	}
	return result, nil
}

// snapshot uses the application's SQLite implementation to take a consistent
// in-memory backup. Opening live WAL files through a second SQLite VFS can
// conflict with the app's locks, so the authorizer runs only on this snapshot.
func snapshot(ctx context.Context, path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := snapshotOnce(ctx, path)
		if err == nil {
			return data, nil
		}
		var sqliteErr *modernc.Error
		if !errors.As(err, &sqliteErr) {
			return nil, err
		}
		// Extended codes such as SQLITE_BUSY_RECOVERY retain the primary
		// result code in the low byte. Retry a fresh snapshot after releasing
		// all backup resources, including locks held during WAL recovery.
		code := sqliteErr.Code() & 0xff
		if code != int(sqlite.BUSY) && code != int(sqlite.LOCKED) {
			return nil, err
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func snapshotOnce(ctx context.Context, path string) ([]byte, error) {
	uri := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var data []byte
	err = conn.Raw(func(raw any) error {
		src, ok := raw.(interface {
			NewBackup(string) (*modernc.Backup, error)
		})
		if !ok {
			return errors.New("backup unavailable")
		}
		backup, err := src.NewBackup(":memory:")
		if err != nil {
			return err
		}
		for {
			if err := ctx.Err(); err != nil {
				backup.Finish()
				return err
			}
			more, err := backup.Step(64)
			if err != nil {
				backup.Finish()
				return err
			}
			if !more {
				break
			}
		}
		dst, err := backup.Commit()
		if err != nil {
			return err
		}
		defer dst.Close()
		serializer, ok := dst.(interface{ Serialize() ([]byte, error) })
		if !ok {
			return errors.New("serialization unavailable")
		}
		data, err = serializer.Serialize()
		return err
	})
	return data, err
}

func openSnapshot(ctx context.Context, dataDir, database string) (*sqlite.Conn, error) {
	if !databases[database] {
		return nil, errors.New("invalid database")
	}
	data, err := snapshot(ctx, filepath.Join(dataDir, database+".db"))
	if err != nil {
		return nil, err
	}
	db, err := sqlite.Open(":memory:")
	if err != nil {
		return nil, err
	}
	db.SetInterrupt(ctx)
	if err := serdes.Deserialize(db, "main", data); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func query(ctx context.Context, dataDir string, request queryRequest) (queryResult, error) {
	if len(request.SQL) == 0 {
		return queryResult{}, errors.New("invalid query")
	}
	db, err := openSnapshot(ctx, dataDir, request.Database)
	if err != nil {
		return queryResult{}, err
	}
	defer db.Close()
	allowed, err := schema(db)
	if err != nil {
		return queryResult{}, err
	}
	db.Limit(sqlite.LIMIT_ATTACHED, 0)
	selected := false
	if err := db.SetAuthorizer(func(action sqlite.AuthorizerActionCode, table, column, schema, inner string) sqlite.AuthorizerReturnCode {
		switch action {
		case sqlite.AUTH_SELECT:
			selected = true
			return sqlite.AUTH_OK
		case sqlite.AUTH_RECURSIVE:
			return sqlite.AUTH_OK
		case sqlite.AUTH_FUNCTION:
			if safeFunctions[strings.ToLower(column)] {
				return sqlite.AUTH_OK
			}
		case sqlite.AUTH_READ:
			columns, exists := allowed[table]
			if exists && (schema == "main" || schema == "") {
				// SQLite reports an empty column for COUNT(*) on a table.
				if column == "" {
					return sqlite.AUTH_OK
				}
				if includes(columns, column) {
					return sqlite.AUTH_OK
				}
			}
		}
		return sqlite.AUTH_DENY
	}); err != nil {
		return queryResult{}, err
	}
	stmt, tail, err := db.Prepare(request.SQL)
	if err != nil {
		return queryResult{}, err
	}
	if stmt == nil {
		return queryResult{}, errors.New("empty statement")
	}
	defer stmt.Close()
	if strings.TrimSpace(tail) != "" || !selected || !stmt.ReadOnly() || stmt.BindCount() != len(request.Params) {
		return queryResult{}, errors.New("only one read-only SELECT is allowed")
	}
	for i, raw := range request.Params {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return queryResult{}, err
		}
		switch value := value.(type) {
		case nil:
			err = stmt.BindNull(i + 1)
		case bool:
			err = stmt.BindBool(i+1, value)
		case json.Number:
			if n, intErr := value.Int64(); intErr == nil {
				err = stmt.BindInt64(i+1, n)
			} else if n, floatErr := value.Float64(); floatErr == nil && !math.IsInf(n, 0) && !math.IsNaN(n) {
				err = stmt.BindFloat(i+1, n)
			} else {
				err = errors.New("invalid numeric parameter")
			}
		case string:
			err = stmt.BindText(i+1, value)
		default:
			err = errors.New("unsupported parameter")
		}
		if err != nil {
			return queryResult{}, err
		}
	}
	result := queryResult{Columns: make([]string, stmt.ColumnCount()), Rows: [][]any{}}
	for i := range result.Columns {
		result.Columns[i] = stmt.ColumnName(i)
	}
	for stmt.Step() {
		row := make([]any, len(result.Columns))
		for i := range row {
			switch stmt.ColumnType(i) {
			case sqlite.INTEGER:
				row[i] = stmt.ColumnInt64(i)
			case sqlite.FLOAT:
				v := stmt.ColumnFloat(i)
				if !math.IsInf(v, 0) && !math.IsNaN(v) {
					row[i] = v
				}
			case sqlite.TEXT:
				row[i] = stmt.ColumnText(i)
			case sqlite.BLOB:
				row[i] = stmt.ColumnBlob(i, nil)
			}
		}
		result.Rows = append(result.Rows, row)
	}
	if err := stmt.Err(); err != nil {
		return queryResult{}, err
	}
	return result, nil
}

func schemaHandler(dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		db, err := openSnapshot(r.Context(), dataDir, r.PathValue("database"))
		if err != nil {
			http.Error(w, "schema unavailable", http.StatusBadRequest)
			return
		}
		defer db.Close()
		result, err := schema(db)
		if err != nil {
			http.Error(w, "schema unavailable", http.StatusBadRequest)
			return
		}
		writeJSON(w, result)
	}
}

func queryHandler(dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var request queryRequest
		if err := decoder.Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		result, err := query(r.Context(), dataDir, request)
		if err != nil {
			http.Error(w, "query rejected or unavailable", http.StatusBadRequest)
			return
		}
		writeJSON(w, result)
	}
}
