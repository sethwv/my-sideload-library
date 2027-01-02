package auth

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sethwv/my-sideload-library/internal/users"
)

func adminAuthenticator(t *testing.T) *Authenticator {
	t.Helper()
	a := testAuthenticator(t)
	for _, name := range []string{"admin", "other-admin"} {
		if err := a.users.Create(name, "password", users.RoleAdmin, true, ""); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func sessionRequest(a *Authenticator, username string, restricted bool) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/admin/users/1/impersonate", nil)
	recorder := httptest.NewRecorder()
	if restricted {
		a.IssueRestrictedSession(recorder, request, username)
	} else {
		a.IssueSession(recorder, request, username)
	}
	request.AddCookie(recorder.Result().Cookies()[0])
	return request
}

func impersonatedRequest(t *testing.T, a *Authenticator) (*http.Request, *http.Cookie) {
	t.Helper()
	admin := sessionRequest(a, "admin", false)
	target, err := a.users.UserByUsername("reader")
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	if _, err := a.IssueImpersonation(recorder, admin, target.ID); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(recorder.Result().Cookies()[0])
	original, _ := admin.Cookie(CookieName)
	return request, original
}

func TestImpersonationRoundTripPreservesIdentityPermissionsAndExpiry(t *testing.T) {
	a := adminAuthenticator(t)
	request, original := impersonatedRequest(t, a)
	username, restricted, valid := a.VerifySession(request)
	if !valid || restricted || username != "reader" {
		t.Fatalf("wrong effective identity: %q, %v, %v", username, restricted, valid)
	}
	handler := a.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := ImpersonatorFromContext(r.Context())
		effective, _ := UsernameFromContext(r.Context())
		if !ok || actor != "admin" || effective != "reader" || a.users.IsAdmin(effective) {
			t.Error("target inherited admin authority or lost actor attribution")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatal("valid impersonation did not authenticate")
	}
	recorder = httptest.NewRecorder()
	actor, target, err := a.EndImpersonation(recorder, request)
	if err != nil || actor != "admin" || target != "reader" {
		t.Fatalf("failed to return: %q %q %v", actor, target, err)
	}
	restored := httptest.NewRequest(http.MethodGet, "/admin/users", nil)
	cookie := recorder.Result().Cookies()[0]
	restored.AddCookie(cookie)
	username, restricted, valid = a.VerifySession(restored)
	if !valid || restricted || username != "admin" {
		t.Fatal("admin session not restored")
	}
	oldPayload, _ := a.verify(original.Value)
	newPayload, _ := a.verify(cookie.Value)
	if oldPayload != newPayload || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("restoration changed the original expiry or cookie protections")
	}
	if _, _, ok := a.Impersonation(restored); ok {
		t.Fatal("restored session is still marked impersonated")
	}
}

func TestOnlyAdminPasswordSessionsCanImpersonate(t *testing.T) {
	for _, role := range []string{users.RoleMember, users.RoleUserManager, users.RoleServerManager, users.RoleAdmin} {
		t.Run(role, func(t *testing.T) {
			a := testAuthenticator(t)
			if err := a.users.Create("actor", "password", role, true, ""); err != nil {
				t.Fatal(err)
			}
			actor, _ := a.users.UserByUsername("actor")
			grant := true
			if err := a.users.SetPermissionOverrides(actor.ID, map[users.Permission]*bool{users.PermissionManageUsers: &grant}); err != nil {
				t.Fatal(err)
			}
			target, _ := a.users.UserByUsername("reader")
			recorder := httptest.NewRecorder()
			_, err := a.IssueImpersonation(recorder, sessionRequest(a, "actor", false), target.ID)
			if (err == nil) != (role == users.RoleAdmin) {
				t.Errorf("role %q impersonation error: %v", role, err)
			}
		})
	}
	a := adminAuthenticator(t)
	target, _ := a.users.UserByUsername("reader")
	if _, err := a.IssueImpersonation(httptest.NewRecorder(), sessionRequest(a, "admin", true), target.ID); err == nil {
		t.Fatal("bookmark-issued admin session could impersonate")
	}
}

func TestImpersonationRejectsInvalidTargetsAndNestedSessions(t *testing.T) {
	a := adminAuthenticator(t)
	admin, _ := a.users.UserByUsername("admin")
	reader, _ := a.users.UserByUsername("reader")
	if err := a.users.SetEnabled(reader.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.users.InviteUser("pending", "pending@example.test", users.RoleMember, true); err != nil {
		t.Fatal(err)
	}
	pending, _ := a.users.UserByUsername("pending")
	for _, id := range []int64{0, -1, 999999, admin.ID, reader.ID, pending.ID} {
		if _, err := a.IssueImpersonation(httptest.NewRecorder(), sessionRequest(a, "admin", false), id); err == nil {
			t.Errorf("invalid target ID %d accepted", id)
		}
	}
	if err := a.users.SetEnabled(reader.ID, true); err != nil {
		t.Fatal(err)
	}
	request, _ := impersonatedRequest(t, a)
	if _, err := a.IssueImpersonation(httptest.NewRecorder(), request, admin.ID); err == nil {
		t.Fatal("nested impersonation accepted")
	}
}

func TestImpersonationRevokedWhenOriginalAdminChanges(t *testing.T) {
	for _, change := range []string{"disabled", "demoted", "deleted"} {
		t.Run(change, func(t *testing.T) {
			a := adminAuthenticator(t)
			request, _ := impersonatedRequest(t, a)
			actor, _ := a.users.UserByUsername("admin")
			var err error
			switch change {
			case "disabled":
				err = a.users.SetEnabled(actor.ID, false)
			case "demoted":
				err = a.users.SetRole(actor.ID, users.RoleMember, true)
			case "deleted":
				err = a.users.Delete(actor.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, _, ok := a.VerifySession(request); ok {
				t.Fatal("impersonation outlived original admin authority")
			}
			if _, _, err := a.EndImpersonation(httptest.NewRecorder(), request); err == nil {
				t.Fatal("return action restored a revoked administrator")
			}
		})
	}
}

func TestReturnWorksWhenTargetIsUnavailable(t *testing.T) {
	for _, change := range []string{"disabled", "deleted", "recreated"} {
		t.Run(change, func(t *testing.T) {
			a := adminAuthenticator(t)
			request, _ := impersonatedRequest(t, a)
			target, _ := a.users.UserByUsername("reader")
			var err error
			if change == "disabled" {
				err = a.users.SetEnabled(target.ID, false)
			} else {
				err = a.users.Delete(target.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if change == "recreated" {
				if err := a.users.Create("reader", "new-password", users.RoleMember, true, ""); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, ok := a.VerifySession(request); ok {
				t.Fatal("unavailable or recreated target retained access")
			}
			if a.CSRFToken(request) == "" {
				t.Fatal("return action has no usable CSRF token")
			}
			recorder := httptest.NewRecorder()
			handler := a.RequireImpersonation(a.RequireCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, _, err := a.EndImpersonation(w, r); err != nil {
					t.Error(err)
				}
				w.WriteHeader(http.StatusNoContent)
			})))
			request.Method = http.MethodPost
			request.Header.Set("X-CSRF-Token", a.CSRFToken(request))
			handler.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusNoContent || len(recorder.Result().Cookies()) != 1 {
				t.Fatalf("return failed for unavailable target: %d", recorder.Code)
			}
		})
	}
}

func TestImpersonationMarkersAndExpiryAreValidated(t *testing.T) {
	a := adminAuthenticator(t)
	actor, _ := a.users.UserByUsername("admin")
	target, _ := a.users.UserByUsername("reader")
	marker := "as:" + strconv.FormatInt(actor.ID, 10) + ":" + strconv.FormatInt(target.ID, 10)
	for _, test := range []struct {
		marker  string
		expired bool
	}{
		{"unknown", false}, {"as:1", false}, {"as:x:2", false}, {"as:0:2", false},
		{"as:1:-1", false}, {"as:1:1", false}, {marker + ":extra", false}, {marker, true},
	} {
		expiry := time.Now().Add(time.Hour).Unix()
		if test.expired {
			expiry = time.Now().Add(-time.Minute).Unix()
		}
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.AddCookie(&http.Cookie{Name: CookieName, Value: a.sign("reader|" + strconv.FormatInt(expiry, 10) + "|" + test.marker)})
		if _, _, ok := a.VerifySession(request); ok {
			t.Errorf("invalid session marker or expiry accepted: %q", test.marker)
		}
	}
	request, _ := impersonatedRequest(t, a)
	cookie, _ := request.Cookie(CookieName)
	cookie.Value = strings.Replace(cookie.Value, ".", ".tampered", 1)
	tampered := httptest.NewRequest(http.MethodGet, "/", nil)
	tampered.AddCookie(cookie)
	if _, _, ok := a.VerifySession(tampered); ok {
		t.Fatal("tampered impersonation cookie accepted")
	}
}
