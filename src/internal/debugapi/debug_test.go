package debugapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sethwv/my-sideload-library/internal/tasks"
)

func TestTokenAndAuthentication(t *testing.T) {
	token, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewToken()
	if err != nil || token == other || len(token) < 40 {
		t.Fatalf("invalid generated tokens: %v", err)
	}
	handler := Handler(token, Config{Version: "test", StartedAt: time.Now()})
	for _, tc := range []struct {
		auth string
		want int
	}{
		{"", http.StatusUnauthorized},
		{"Bearer " + other, http.StatusUnauthorized},
		{"Bearer " + token, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, "/status", nil)
		req.Header.Set("Authorization", tc.auth)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != tc.want || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("response: %d %v", res.Code, res.Header())
		}
		if strings.Contains(res.Body.String(), token) {
			t.Fatal("response exposed token")
		}
	}
}

func TestTaskDiagnostics(t *testing.T) {
	store, err := tasks.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	manager := tasks.New(store)
	manager.Register(tasks.Task{Key: "watcher", Name: "Watcher", Kind: tasks.KindService}, nil)
	handler := Handler("token", Config{Tasks: manager})
	req := httptest.NewRequest(http.MethodGet, "/tasks", nil)
	req.Header.Set("Authorization", "Bearer token")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"key":"watcher"`) {
		t.Fatalf("task response: %d %s", res.Code, res.Body)
	}
	if strings.Contains(res.Body.String(), "error") {
		t.Fatalf("task response exposed error details: %s", res.Body)
	}
}

func TestEndpoints(t *testing.T) {
	handler := Handler("test-token", Config{Version: "test", StartedAt: time.Now()})
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/", 200}, {"GET", "/status", 200},
		{"GET", "/tasks", 503}, {"GET", "/missing", 404},
		{"POST", "/query", 400}, {"POST", "/status", 405},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer test-token")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != tc.want {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, res.Code, tc.want)
		}
		if res.Code == 200 && !json.Valid(res.Body.Bytes()) {
			t.Errorf("%s returned invalid JSON", tc.path)
		}
	}
}
