package debugapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sethwv/my-sideload-library/internal/index"
	"github.com/sethwv/my-sideload-library/internal/tasks"
	"github.com/sethwv/my-sideload-library/internal/users"
	_ "modernc.org/sqlite"
)

func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, schema := range map[string]string{
		"index": `CREATE TABLE books (id INTEGER PRIMARY KEY, title TEXT, parse_error TEXT);
			INSERT INTO books VALUES (1, 'Example', 'secret-value');
			CREATE TABLE sensitive_columns(table_name TEXT, column_name TEXT);
			INSERT INTO sensitive_columns VALUES('books', 'parse_error');`,
		"users": `CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, password_hash TEXT, bookmark_token_hash TEXT);
			INSERT INTO users VALUES (1, 'reader', 'secret-value', 'secret-value');
			CREATE TABLE sensitive_columns(table_name TEXT, column_name TEXT);
			INSERT INTO sensitive_columns VALUES('users', 'password_hash'), ('users', 'bookmark_token_hash');
			CREATE VIEW safe_looking AS SELECT password_hash AS username FROM users;`,
		"tasks": `CREATE TABLE task_runs (id INTEGER PRIMARY KEY, task_key TEXT, status TEXT, error_text TEXT);
			INSERT INTO task_runs VALUES (1, 'rescan', 'failed', 'secret-value');
			CREATE TABLE sensitive_columns(table_name TEXT, column_name TEXT);
			INSERT INTO sensitive_columns VALUES('task_runs', 'error_text');`,
	} {
		db, err := sql.Open("sqlite", filepath.Join(dir, name+".db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(schema); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCurrentApplicationSchemas(t *testing.T) {
	dir := t.TempDir()
	indexDB, err := index.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer indexDB.Close()
	if _, err := query(context.Background(), dir, queryRequest{Database: "index", SQL: "SELECT record_json FROM library_recovery"}); err == nil {
		t.Fatal("recovery archive exposed through diagnostics")
	}
	userDB, err := users.Open(filepath.Join(dir, "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer userDB.Close()
	taskDB, err := tasks.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer taskDB.Close()
	for database, table := range map[string]string{"index": "books", "users": "users", "tasks": "task_runs"} {
		t.Run(database, func(t *testing.T) {
			if _, err := query(context.Background(), dir, queryRequest{Database: database, SQL: "SELECT count(*) FROM " + table}); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, statement := range []string{
		"SELECT password_hash FROM users",
		"SELECT bookmark_token_hash FROM users",
		"SELECT reset_token_hash FROM users",
		"SELECT invite_token_hash FROM users",
		"SELECT password FROM smtp_settings",
		"SELECT hardcover_token FROM integration_settings",
		"SELECT chaptarr_api_key FROM integration_settings",
		"SELECT session_secret FROM bootstrap_settings",
		"SELECT secret FROM user_connections",
	} {
		if _, err := query(context.Background(), dir, queryRequest{Database: "users", SQL: statement}); err == nil {
			t.Errorf("actual schema exposed sensitive column: %s", statement)
		}
	}
	for _, statement := range []string{
		"SELECT chaptarr_url FROM integration_settings",
		"SELECT public_url FROM general_settings",
		"SELECT cover_url, cover_path FROM connection_items",
	} {
		if _, err := query(context.Background(), dir, queryRequest{Database: "users", SQL: statement}); err != nil {
			t.Errorf("URL or path not accessible: %s: %v", statement, err)
		}
	}
}

func TestQueryAllowlist(t *testing.T) {
	dir := fixture(t)
	for _, tc := range []struct{ db, sql string }{
		{"index", "SELECT id, title FROM books"},
		{"users", "SELECT username FROM users WHERE id = 1"},
		{"tasks", "SELECT count(*) FROM task_runs"},
		{"users", "WITH x AS (SELECT username FROM users) SELECT upper(username) FROM x"},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			result, err := query(context.Background(), dir, queryRequest{Database: tc.db, SQL: tc.sql})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Rows) != 1 {
				t.Fatalf("unexpected result: %+v", result)
			}
		})
	}
}

func TestQueryRejectsBypasses(t *testing.T) {
	dir := fixture(t)
	for _, tc := range []struct{ db, sql string }{
		{"users", "SELECT password_hash FROM users"},
		{"users", "SELECT * FROM users"},
		{"users", "SELECT hex(password_hash) FROM users"},
		{"users", "SELECT u.password_hash AS username FROM users u"},
		{"users", "SELECT (SELECT password_hash FROM users)"},
		{"users", "SELECT username FROM safe_looking"},
		{"users", "SELECT * FROM sensitive_columns"},
		{"users", "SELECT sql FROM sqlite_master"},
		{"users", "PRAGMA table_info(users)"},
		{"users", "ATTACH DATABASE ':memory:' AS other"},
		{"users", "DELETE FROM users"},
		{"users", "UPDATE users SET username='changed' RETURNING username"},
		{"users", "SELECT username FROM users; DELETE FROM users"},
		{"users", "SELECT load_extension('/tmp/bad')"},
		{"tasks", "SELECT error_text FROM task_runs"},
		{"index", "SELECT parse_error FROM books"},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			result, err := query(context.Background(), dir, queryRequest{Database: tc.db, SQL: tc.sql})
			if err == nil {
				t.Fatalf("query accepted: %+v", result)
			}
		})
	}
	result, err := query(context.Background(), dir, queryRequest{Database: "users", SQL: "SELECT username FROM users"})
	if err != nil || len(result.Rows) != 1 || result.Rows[0][0] != "reader" {
		t.Fatalf("database changed: %+v %v", result, err)
	}
}

func TestMissingSensitiveMetadataFailsClosed(t *testing.T) {
	dir := fixture(t)
	db, err := sql.Open("sqlite", filepath.Join(dir, "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("DROP TABLE sensitive_columns"); err != nil {
		t.Fatal(err)
	}
	if _, err := query(context.Background(), dir, queryRequest{Database: "users", SQL: "SELECT username FROM users"}); err == nil {
		t.Fatal("query succeeded without sensitive column metadata")
	}
}

func TestQueryHTTP(t *testing.T) {
	dir := fixture(t)
	handler := Handler("token", Config{DataDir: dir})
	for _, tc := range []struct {
		path, method, body string
		want               int
	}{
		{"/schema/users", "GET", "", 200},
		{"/query", "POST", `{"database":"users","sql":"SELECT username FROM users"}`, 200},
		{"/query", "POST", `{"database":"users","sql":"SELECT password_hash FROM users"}`, 400},
		{"/query", "POST", `{"database":"users","sql":"SELECT username FROM users"} garbage`, 400},
		{"/schema/invalid", "GET", "", 400},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer token")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != tc.want || strings.Contains(res.Body.String(), "secret-value") {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, res.Code, res.Body)
		}
	}
}

func TestNewColumnsAndExclusions(t *testing.T) {
	dir := fixture(t)
	db, err := sql.Open("sqlite", filepath.Join(dir, "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`ALTER TABLE users ADD COLUMN new_public TEXT;
		ALTER TABLE users ADD COLUMN new_secret TEXT;
		INSERT INTO sensitive_columns VALUES ('USERS', 'NEW_SECRET')`); err != nil {
		t.Fatal(err)
	}
	if _, err := query(context.Background(), dir, queryRequest{Database: "users", SQL: "SELECT new_secret FROM users"}); err == nil {
		t.Fatal("query accepted an excluded column")
	}
	if _, err := query(context.Background(), dir, queryRequest{Database: "users", SQL: "SELECT new_public FROM users"}); err != nil {
		t.Fatalf("new ordinary column should be available: %v", err)
	}
}

func TestSnapshotsDuringWALWrites(t *testing.T) {
	dir := fixture(t)
	db, err := sql.Open("sqlite", filepath.Join(dir, "users.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 25; i++ {
			if _, err := db.Exec("UPDATE users SET username = ? WHERE id = 1", "reader"); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	defer func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for i := 0; i < 5; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		result, err := query(ctx, dir, queryRequest{Database: "users", SQL: "SELECT username FROM users"})
		cancel()
		if err != nil || len(result.Rows) != 1 {
			t.Fatalf("snapshot during writes: %+v %v", result, err)
		}
	}
}

func TestSnapshotRetriesRespectCancellation(t *testing.T) {
	dir := fixture(t)
	path := filepath.Join(dir, "users.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")

	// This lock forces the same primary BUSY result as WAL recovery, without
	// relying on the scheduler to overlap a write with snapshot initialization.
	if _, err := snapshotOnce(context.Background(), path); err == nil {
		t.Fatal("snapshot unexpectedly succeeded while exclusively locked")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := snapshot(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("snapshot under contention = %v, want context deadline", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("snapshot did not respect cancellation promptly")
	}
	if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot(context.Background(), path); err != nil {
		t.Fatalf("snapshot after releasing lock: %v", err)
	}
}

func TestQueryResultsAndCancellation(t *testing.T) {
	dir := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := query(ctx, dir, queryRequest{Database: "users", SQL: "WITH RECURSIVE x(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM x) SELECT sum(n) FROM x"})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("query was not cancelled promptly: %v", err)
	}
	result, err := query(context.Background(), dir, queryRequest{Database: "users", SQL: "WITH RECURSIVE x(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM x WHERE n<300) SELECT n FROM x"})
	if err != nil || len(result.Rows) != 300 {
		t.Fatalf("full results: %+v %v", result, err)
	}
	result, err = query(context.Background(), dir, queryRequest{Database: "users", SQL: "SELECT printf('%05000d', 1)"})
	if err != nil || len(result.Rows) != 1 || len(result.Rows[0][0].(string)) != 5000 {
		t.Fatalf("full cell: %+v %v", result, err)
	}
	params := []json.RawMessage{json.RawMessage(`"reader"`)}
	result, err = query(context.Background(), dir, queryRequest{Database: "users", SQL: "SELECT username FROM users WHERE username = ?", Params: params})
	if err != nil || len(result.Rows) != 1 {
		t.Fatalf("parameter query: %+v %v", result, err)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "secret-value") {
		t.Fatal("query leaked a secret")
	}
	result, err = query(context.Background(), dir, queryRequest{Database: "users", SQL: "SELECT ?", Params: []json.RawMessage{json.RawMessage(`9007199254740993`)}})
	if err != nil || len(result.Rows) != 1 || result.Rows[0][0] != int64(9007199254740993) {
		t.Fatalf("integer parameter lost precision: %+v %v", result, err)
	}
}
