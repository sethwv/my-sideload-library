package web

import (
	"errors"
	"net/http"

	"github.com/sethwv/my-sideload-library/internal/auth"
	"github.com/sethwv/my-sideload-library/internal/connections"
	"github.com/sethwv/my-sideload-library/internal/connections/goodreadsapi"
	"github.com/sethwv/my-sideload-library/internal/users"
)

func (s *Server) goodreadsAPISource() connections.ShelfSource {
	if s.GoodreadsAPI != nil {
		return s.GoodreadsAPI
	}
	return goodreadsapi.New(nil)
}

func safeGoodreadsAPIError(err error) string {
	var failure *goodreadsapi.Error
	if errors.As(err, &failure) {
		return failure.Message
	}
	return "Could not sync Goodreads API (Experimental). Try again later or use CSV. Your imported shelves have not changed."
}

// The caller holds the connection lock for validation through commit.
func (s *Server) prepareGoodreadsAPI(w http.ResponseWriter, r *http.Request, username string) (*users.Connection, string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return nil, "", false
	}
	stored, err := s.Users.ListConnections(username)
	if err != nil {
		http.Error(w, "failed to load Goodreads settings", http.StatusInternalServerError)
		return nil, "", false
	}
	connection := connectionForProvider(stored, "goodreads")
	if goodreadsMode(connection) != "api" {
		http.Error(w, "select API (Experimental) mode first", http.StatusConflict)
		return nil, "", false
	}
	id, err := goodreadsapi.NormalizeProfile(r.PostForm.Get("profile"))
	if err != nil {
		s.renderConnections(w, r, "Enter a numeric Goodreads user ID or an HTTPS Goodreads profile URL.", "")
		return nil, "", false
	}
	return connection, id, true
}

func (s *Server) AccountGoodreadsAPIDiscover(w http.ResponseWriter, r *http.Request) {
	username, _ := auth.UsernameFromContext(r.Context())
	unlock := s.lockConnection(username, "goodreads")
	defer unlock()
	connection, id, ok := s.prepareGoodreadsAPI(w, r, username)
	if !ok {
		return
	}
	shelves, err := s.goodreadsAPISource().Discover(r.Context(), id)
	if err != nil {
		s.renderConnections(w, r, safeGoodreadsAPIError(err), "")
		return
	}
	stored, err := s.Users.ConnectionShelves(username, "goodreads")
	if err != nil {
		http.Error(w, "failed to load Goodreads shelves", http.StatusInternalServerError)
		return
	}
	selected := map[string]bool{}
	if connection.RemoteUserID == id {
		for _, shelf := range stored {
			selected[shelf.RemoteKey] = shelf.Selected
		}
	}
	options := make([]users.ConnectionShelf, 0, len(shelves))
	for _, shelf := range shelves {
		options = append(options, users.ConnectionShelf{RemoteKey: shelf.Key, Name: shelf.Name, Selected: selected[shelf.Key]})
	}
	s.renderConnectionData(w, r, "", "Public shelves discovered. Select shelves and sync to import their books.", map[string]any{
		"GoodreadsProfileID": id, "GoodreadsAPIShelves": options,
		"GoodreadsReplaceProfile": len(stored) > 0 && connection.RemoteUserID != id,
	})
}

func (s *Server) AccountGoodreadsAPISync(w http.ResponseWriter, r *http.Request) {
	username, _ := auth.UsernameFromContext(r.Context())
	unlock := s.lockConnection(username, "goodreads")
	defer unlock()
	connection, id, ok := s.prepareGoodreadsAPI(w, r, username)
	if !ok {
		return
	}
	stored, err := s.Users.ConnectionShelves(username, "goodreads")
	if err != nil {
		http.Error(w, "failed to load Goodreads shelves", http.StatusInternalServerError)
		return
	}
	replacing := len(stored) > 0 && connection.RemoteUserID != id
	if replacing && r.PostForm.Get("replace_profile") != "on" {
		s.renderConnections(w, r, "Discover this profile's shelves and confirm replacement before importing a different library.", "")
		return
	}
	selected := append([]string{}, r.PostForm["shelves"]...)
	if len(selected) > 1000 {
		http.Error(w, "too many selected shelves", http.StatusBadRequest)
		return
	}
	if err := s.syncGoodreadsAPI(r.Context(), username, id, selected, replacing); err != nil {
		s.renderConnections(w, r, safeGoodreadsAPIError(err), "")
		return
	}
	s.renderConnections(w, r, "", "Goodreads shelves synced.")
}
