package web

import (
	"net/http"
	"strconv"

	"github.com/sethwv/my-sideload-library/internal/auth"
)

func (s *Server) AdminUsersImpersonate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	target, err := s.Auth.IssueImpersonation(w, r, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	actor, _ := auth.UsernameFromContext(r.Context())
	s.log().Info("admin impersonation started", "actor", actor, "target", target)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) StopImpersonation(w http.ResponseWriter, r *http.Request) {
	actor, target, err := s.Auth.EndImpersonation(w, r)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.log().Info("admin impersonation ended", "actor", actor, "target", target)
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}
