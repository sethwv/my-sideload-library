package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/sethwv/my-sideload-library/internal/users"
)

func (a *Authenticator) readImpersonationMarker(identity *sessionIdentity, marker string) bool {
	fields := strings.Split(marker, ":")
	if len(fields) != 3 || fields[0] != "as" {
		return false
	}
	actorID, actorErr := strconv.ParseInt(fields[1], 10, 64)
	targetID, targetErr := strconv.ParseInt(fields[2], 10, 64)
	if actorErr != nil || targetErr != nil || actorID <= 0 || targetID <= 0 || actorID == targetID {
		return false
	}
	actor, err := a.users.UserByID(actorID)
	if err != nil || actor == nil || !actor.Enabled || actor.Role != users.RoleAdmin || actor.InvitePending {
		return false
	}
	identity.actor, identity.targetID = actor, targetID
	return true
}

// IssueImpersonation retains the initiating session's expiry and signs both
// account IDs. It never gives the target the original admin's permissions.
func (a *Authenticator) IssueImpersonation(w http.ResponseWriter, r *http.Request, targetID int64) (string, error) {
	identity, ok := a.readSession(r, false)
	if !ok || identity.restricted || identity.actor != nil {
		return "", errors.New("impersonation requires an administrator password session")
	}
	actor, err := a.users.UserByUsername(identity.username)
	if err != nil || actor == nil || actor.Role != users.RoleAdmin || !actor.Enabled {
		return "", errors.New("only administrators can impersonate users")
	}
	target, err := a.users.UserByID(targetID)
	if err != nil || target == nil || !target.Enabled || target.InvitePending || target.ID == actor.ID {
		return "", errors.New("choose another enabled user with a completed account")
	}
	payload := fmt.Sprintf("%s|%d|as:%d:%d", target.Username, identity.expires.Unix(), actor.ID, target.ID)
	a.setSessionCookie(w, r, payload, identity.expires)
	return target.Username, nil
}

// Impersonation remains verifiable for returning even after the target account
// is disabled or deleted. It grants no access to normal target-user routes.
func (a *Authenticator) Impersonation(r *http.Request) (actor, target string, ok bool) {
	identity, valid := a.readSession(r, true)
	if !valid || identity.actor == nil {
		return "", "", false
	}
	return identity.actor.Username, identity.username, true
}

func (a *Authenticator) EndImpersonation(w http.ResponseWriter, r *http.Request) (actor, target string, err error) {
	identity, valid := a.readSession(r, true)
	if !valid || identity.actor == nil {
		return "", "", errors.New("no valid administrator impersonation session")
	}
	payload := identity.actor.Username + "|" + strconv.FormatInt(identity.expires.Unix(), 10)
	a.setSessionCookie(w, r, payload, identity.expires)
	return identity.actor.Username, identity.username, nil
}

// RequireAdmin checks the actual role, not a delegatable permission. An
// impersonated administrator cannot start another impersonation.
func (a *Authenticator) RequireAdmin(next http.Handler) http.Handler {
	return a.RequireFull(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, _ := UsernameFromContext(r.Context())
		if _, impersonating := ImpersonatorFromContext(r.Context()); impersonating || !a.users.IsAdmin(username) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// RequireImpersonation is for the return action only. The target may no longer
// exist, but the initiating administrator must still be enabled and an admin.
func (a *Authenticator) RequireImpersonation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, valid := a.readSession(r, true)
		if !valid || identity.actor == nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		ctx := context.WithValue(r.Context(), usernameContextKey, identity.username)
		ctx = context.WithValue(ctx, impersonatorContextKey, identity.actor.Username)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func ImpersonatorFromContext(ctx context.Context) (string, bool) {
	actor, _ := ctx.Value(impersonatorContextKey).(string)
	return actor, actor != ""
}
