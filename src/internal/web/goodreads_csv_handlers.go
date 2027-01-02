package web

import (
	"net/http"

	"github.com/sethwv/my-sideload-library/internal/auth"
	"github.com/sethwv/my-sideload-library/internal/connections"
	"github.com/sethwv/my-sideload-library/internal/users"
)

func (s *Server) AccountGoodreadsUpload(w http.ResponseWriter, r *http.Request) {
	username, _ := auth.UsernameFromContext(r.Context())
	unlock := s.lockConnection(username, "goodreads")
	defer unlock()
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		s.renderConnections(w, r, "upload a Goodreads CSV smaller than 10 MB", "")
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("file")
	if err != nil {
		s.renderConnections(w, r, "choose a Goodreads CSV file", "")
		return
	}
	defer file.Close()
	snapshot, err := connections.ParseGoodreadsCSV(file)
	if err != nil {
		s.renderConnections(w, r, err.Error(), "")
		return
	}
	if err := connections.ReconcileImport(username, "goodreads", snapshot, s.Users, s.DB, users.ConnectionImportSettings{Mode: "csv"}); err != nil {
		http.Error(w, "failed to import Goodreads library", http.StatusInternalServerError)
		return
	}
	if err := s.Users.SetConnectionSyncResult(username, "goodreads", true, 0, ""); err != nil {
		http.Error(w, "library imported but status could not be saved", http.StatusInternalServerError)
		return
	}
	s.renderConnections(w, r, "", "Goodreads import saved. Select shelves to sync.")
}

func (s *Server) AccountGoodreadsShelves(w http.ResponseWriter, r *http.Request) {
	username, _ := auth.UsernameFromContext(r.Context())
	unlock := s.lockConnection(username, "goodreads")
	defer unlock()
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	shelves, err := s.Users.ConnectionShelves(username, "goodreads")
	if err != nil {
		http.Error(w, "failed to load Goodreads shelves", http.StatusInternalServerError)
		return
	}
	for _, shelf := range shelves {
		if err := s.Users.SetConnectionShelfSelection(username, "goodreads", shelf.RemoteKey, r.PostForm.Get("shelf-"+shelf.RemoteKey) == "on"); err != nil {
			http.Error(w, "failed to save Goodreads shelves", http.StatusInternalServerError)
			return
		}
	}
	if err := s.reconcileStoredConnection(username, "goodreads"); err != nil {
		http.Error(w, "failed to sync Goodreads shelves", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account/connections?provider=goodreads", http.StatusSeeOther)
}
