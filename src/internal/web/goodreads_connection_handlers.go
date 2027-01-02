package web

import (
	"hash/fnv"
	"net/http"

	"github.com/sethwv/my-sideload-library/internal/auth"
	"github.com/sethwv/my-sideload-library/internal/users"
)

var goodreadsModes = []struct{ Value, Label string }{
	{"csv", "CSV"},
	{"api", "API (Experimental)"},
}

func goodreadsMode(connection *users.Connection) string {
	if connection != nil {
		for _, mode := range goodreadsModes {
			if connection.SourceMode == mode.Value {
				return mode.Value
			}
		}
	}
	return "csv"
}

// Bounded lock stripes serialize mutations without retaining per-user locks
// forever. No mode's backend depends on another mode to coordinate writes.
func (s *Server) lockConnection(username, provider string) func() {
	key := fnv.New32a()
	_, _ = key.Write([]byte(username + "\x00" + provider))
	lock := &s.connectionLocks[key.Sum32()%uint32(len(s.connectionLocks))]
	lock.Lock()
	return lock.Unlock
}

func (s *Server) AccountGoodreadsMode(w http.ResponseWriter, r *http.Request) {
	username, _ := auth.UsernameFromContext(r.Context())
	unlock := s.lockConnection(username, "goodreads")
	defer unlock()
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	selected := r.PostForm.Get("mode")
	valid := false
	for _, mode := range goodreadsModes {
		valid = valid || mode.Value == selected
	}
	if !valid {
		http.Error(w, "invalid Goodreads mode", http.StatusBadRequest)
		return
	}
	if err := s.Users.SetConnectionMode(username, "goodreads", selected); err != nil {
		http.Error(w, "failed to save Goodreads mode", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account/connections?provider=goodreads", http.StatusSeeOther)
}

func (s *Server) AccountGoodreadsDisconnect(w http.ResponseWriter, r *http.Request) {
	s.disconnectConnection(w, r, "goodreads")
}
