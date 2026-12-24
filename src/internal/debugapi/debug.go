// Package debugapi exposes opt-in, read-only operational diagnostics.
package debugapi

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/sethwv/my-sideload-library/internal/index"
	"github.com/sethwv/my-sideload-library/internal/tasks"
)

type integration interface {
	Enabled() bool
}

type Config struct {
	Version   string
	BuildDate string
	StartedAt time.Time
	Tasks     *tasks.Manager
	DataDir   string
	Index     *index.DB
	Hardcover integration
	Chaptarr  integration
}

// NewToken returns a cryptographically random, process-local bearer token.
func NewToken() (string, error) {
	var data [32]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data[:]), nil
}

// Handler serves only explicitly selected, non-secret diagnostics.
func Handler(token string, cfg Config) http.Handler {
	mux := http.NewServeMux()
	querySlots := make(chan struct{}, 2)
	limitQueries := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			select {
			case querySlots <- struct{}{}:
				defer func() { <-querySlots }()
			default:
				http.Error(w, "too many queries", http.StatusTooManyRequests)
				return
			}
			handler(w, r)
		}
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{
			"api_version": 1,
			"endpoints":   []string{"/", "/status", "/library", "/tasks", "/schema/{database}", "/query"},
			"custom_sql":  "read-only",
		})
	})
	mux.HandleFunc("GET /schema/{database}", limitQueries(schemaHandler(cfg.DataDir)))
	mux.HandleFunc("POST /query", limitQueries(queryHandler(cfg.DataDir)))
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		status := map[string]any{
			"version": cfg.Version, "build_date": cfg.BuildDate,
			"started_at": cfg.StartedAt, "uptime_seconds": int64(time.Since(cfg.StartedAt).Seconds()),
		}
		if cfg.Hardcover != nil {
			status["hardcover_enabled"] = cfg.Hardcover.Enabled()
		}
		if cfg.Chaptarr != nil {
			status["chaptarr_enabled"] = cfg.Chaptarr.Enabled()
		}
		writeJSON(w, status)
	})
	mux.HandleFunc("GET /library", func(w http.ResponseWriter, r *http.Request) {
		if cfg.Index == nil {
			http.Error(w, "library diagnostics unavailable", http.StatusServiceUnavailable)
			return
		}
		count, err := cfg.Index.Count(index.Filter{})
		if err != nil {
			http.Error(w, "library diagnostics unavailable", http.StatusServiceUnavailable)
			return
		}
		stats, err := cfg.Index.GetEnrichmentStats()
		if err != nil {
			http.Error(w, "library diagnostics unavailable", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, map[string]any{
			"books":      count,
			"enrichment": map[string]int{"pending": stats.Pending, "done": stats.Done, "no_match": stats.NoMatch, "error": stats.Errored},
		})
	})
	mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) {
		if cfg.Tasks == nil {
			http.Error(w, "task diagnostics unavailable", http.StatusServiceUnavailable)
			return
		}
		summaries, err := cfg.Tasks.Summaries()
		if err != nil {
			http.Error(w, "task diagnostics unavailable", http.StatusServiceUnavailable)
			return
		}
		type task struct {
			Key          string     `json:"key"`
			Name         string     `json:"name"`
			Kind         tasks.Kind `json:"kind"`
			Status       string     `json:"status"`
			Disabled     bool       `json:"disabled"`
			LastStarted  time.Time  `json:"last_started"`
			LastFinished time.Time  `json:"last_finished"`
			NextRunAt    time.Time  `json:"next_run_at"`
		}
		result := make([]task, 0, len(summaries))
		for _, s := range summaries {
			result = append(result, task{s.Key, s.Name, s.Kind, s.Status, s.Disabled, s.LastStarted, s.LastFinished, s.NextRunAt})
		}
		writeJSON(w, result)
	})
	expected := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		actual := sha256.Sum256([]byte(strings.TrimPrefix(header, "Bearer ")))
		if token == "" || subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
