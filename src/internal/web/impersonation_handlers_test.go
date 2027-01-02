package web

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/sethwv/my-sideload-library/internal/users"
)

func impersonationTestServer(t *testing.T) *Server {
	t.Helper()
	server := newAccountTestServer(t)
	for name, role := range map[string]string{"admin": users.RoleAdmin, "manager": users.RoleUserManager, "reader": users.RoleMember} {
		if err := server.Users.Create(name, "password", role, true, ""); err != nil {
			t.Fatal(err)
		}
	}
	return server
}

func impersonateUser(t *testing.T, server *Server, actor, target string, csrf bool) *httptest.ResponseRecorder {
	t.Helper()
	user, err := server.Users.UserByUsername(target)
	if err != nil || user == nil {
		t.Fatalf("target not found: %v", err)
	}
	id := strconv.FormatInt(user.ID, 10)
	request := authenticatedRequest(t, server, http.MethodPost, "/admin/users/"+id+"/impersonate", actor, url.Values{})
	request.SetPathValue("id", id)
	if csrf {
		request.Header.Set("X-CSRF-Token", server.Auth.CSRFToken(request))
	}
	recorder := httptest.NewRecorder()
	server.Auth.RequireAdmin(server.Auth.RequireCSRF(http.HandlerFunc(server.AdminUsersImpersonate))).ServeHTTP(recorder, request)
	return recorder
}

func requestWithCookie(cookie *http.Cookie, method, path string) *http.Request {
	request := httptest.NewRequest(method, path, nil)
	request.AddCookie(cookie)
	return request
}

func TestAdminImpersonationUIAndReturn(t *testing.T) {
	server := impersonationTestServer(t)
	var audit bytes.Buffer
	server.Logger = slog.New(slog.NewJSONHandler(&audit, nil))
	request := authenticatedRequest(t, server, http.MethodGet, "/admin/users", "admin", nil)
	recorder := httptest.NewRecorder()
	server.Auth.RequireManageUsers(http.HandlerFunc(server.AdminUsers)).ServeHTTP(recorder, request)
	if recorder.Code != 200 || strings.Count(recorder.Body.String(), ">Log in as</button>") != 2 {
		t.Fatalf("admin impersonation controls missing or include self: %d", recorder.Code)
	}
	table := strings.SplitN(strings.SplitN(recorder.Body.String(), `<table class="admin-users">`, 2)[1], "</table>", 2)[0]
	if strings.Contains(table, "/impersonate") || strings.Contains(table, "<button") {
		t.Fatal("user table should keep its compact Manage links, not impersonation buttons")
	}
	reader, _ := server.Users.UserByUsername("reader")
	modalID := `id="manage-user-` + strconv.FormatInt(reader.ID, 10) + `"`
	modal := strings.SplitN(recorder.Body.String(), modalID, 2)[1]
	if strings.Index(modal, `class="modal-danger-zone"`) > strings.Index(modal, `/impersonate"`) {
		t.Fatal("impersonation action should be grouped with Disable and Delete at the bottom")
	}
	actions := strings.SplitN(strings.SplitN(modal, `class="modal-account-actions">`, 2)[1], "</div>", 2)[0]
	disable, remove, impersonate := strings.Index(actions, "/enabled"), strings.Index(actions, "/delete"), strings.Index(actions, "/impersonate")
	if disable < 0 || remove <= disable || impersonate <= remove {
		t.Fatal("account actions should share one row in Disable, Delete, Log in as order")
	}
	start := impersonateUser(t, server, "admin", "reader", true)
	if start.Code != http.StatusSeeOther || start.Header().Get("Location") != "/" {
		t.Fatalf("impersonation failed: %d %s", start.Code, start.Body.String())
	}
	cookie := start.Result().Cookies()[0]
	request = requestWithCookie(cookie, http.MethodGet, "/account")
	recorder = httptest.NewRecorder()
	server.Auth.RequireFull(http.HandlerFunc(server.AccountConnections)).ServeHTTP(recorder, request)
	body := recorder.Body.String()
	for _, text := range []string{"impersonation-banner", "impersonation-banner-content", "impersonation-banner-actions", "Logged in as <strong>reader</strong>", "Your admin account: <strong>admin</strong>", "Return to admin"} {
		if recorder.Code != 200 || !strings.Contains(body, text) {
			t.Fatalf("impersonation banner missing %q: %d", text, recorder.Code)
		}
	}
	request = requestWithCookie(cookie, http.MethodGet, "/admin/users")
	recorder = httptest.NewRecorder()
	server.Auth.RequireManageUsers(http.HandlerFunc(server.AdminUsers)).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatal("impersonated member inherited admin permissions")
	}
	request = requestWithCookie(cookie, http.MethodPost, "/account/impersonation/stop")
	request.Header.Set("X-CSRF-Token", server.Auth.CSRFToken(request))
	recorder = httptest.NewRecorder()
	server.Auth.RequireImpersonation(server.Auth.RequireCSRF(http.HandlerFunc(server.StopImpersonation))).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != "/admin/users" {
		t.Fatalf("return failed: %d", recorder.Code)
	}
	restored := requestWithCookie(recorder.Result().Cookies()[0], http.MethodGet, "/admin/users")
	username, restricted, valid := server.Auth.VerifySession(restored)
	if !valid || restricted || username != "admin" {
		t.Fatal("return did not restore the original administrator")
	}
	for _, text := range []string{"admin impersonation started", "admin impersonation ended", `"actor":"admin"`, `"target":"reader"`} {
		if !strings.Contains(audit.String(), text) {
			t.Errorf("audit event missing %q", text)
		}
	}
	if strings.Contains(audit.String(), cookie.Value) {
		t.Fatal("audit log contains a session credential")
	}
}

func TestImpersonationStartAndReturnRequireCSRF(t *testing.T) {
	server := impersonationTestServer(t)
	if result := impersonateUser(t, server, "admin", "reader", false); result.Code != http.StatusForbidden {
		t.Fatal("start accepted without CSRF")
	}
	start := impersonateUser(t, server, "admin", "reader", true)
	request := requestWithCookie(start.Result().Cookies()[0], http.MethodPost, "/account/impersonation/stop")
	recorder := httptest.NewRecorder()
	server.Auth.RequireImpersonation(server.Auth.RequireCSRF(http.HandlerFunc(server.StopImpersonation))).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden || len(recorder.Result().Cookies()) != 0 {
		t.Fatal("return accepted without CSRF")
	}
}

func TestUserManagerAndDelegatedUsersCannotImpersonate(t *testing.T) {
	server := impersonationTestServer(t)
	reader, _ := server.Users.UserByUsername("reader")
	grant := true
	if err := server.Users.SetPermissionOverrides(reader.ID, map[users.Permission]*bool{users.PermissionManageUsers: &grant}); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"manager", "reader"} {
		result := impersonateUser(t, server, actor, "admin", true)
		if result.Code != http.StatusForbidden {
			t.Fatalf("%s could impersonate an administrator", actor)
		}
		request := authenticatedRequest(t, server, http.MethodGet, "/admin/users", actor, nil)
		recorder := httptest.NewRecorder()
		server.Auth.RequireManageUsers(http.HandlerFunc(server.AdminUsers)).ServeHTTP(recorder, request)
		if recorder.Code != 200 || strings.Contains(recorder.Body.String(), ">Log in as</button>") {
			t.Fatalf("%s sees impersonation controls", actor)
		}
	}
}

func TestNestedAdminImpersonationIsBlocked(t *testing.T) {
	server := impersonationTestServer(t)
	if err := server.Users.Create("other-admin", "password", users.RoleAdmin, true, ""); err != nil {
		t.Fatal(err)
	}
	start := impersonateUser(t, server, "admin", "other-admin", true)
	cookie := start.Result().Cookies()[0]
	request := requestWithCookie(cookie, http.MethodPost, "/admin/users/1/impersonate")
	request.SetPathValue("id", "1")
	request.Header.Set("X-CSRF-Token", server.Auth.CSRFToken(request))
	recorder := httptest.NewRecorder()
	server.Auth.RequireAdmin(server.Auth.RequireCSRF(http.HandlerFunc(server.AdminUsersImpersonate))).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatal("nested admin impersonation allowed")
	}
	request = requestWithCookie(cookie, http.MethodGet, "/admin/users")
	recorder = httptest.NewRecorder()
	server.Auth.RequireManageUsers(http.HandlerFunc(server.AdminUsers)).ServeHTTP(recorder, request)
	if recorder.Code != 200 || strings.Contains(recorder.Body.String(), ">Log in as</button>") {
		t.Fatal("nested impersonation controls rendered")
	}
}

func TestUnavailableTargetCanReturnFromLoginPage(t *testing.T) {
	server := impersonationTestServer(t)
	start := impersonateUser(t, server, "admin", "reader", true)
	target, _ := server.Users.UserByUsername("reader")
	if err := server.Users.SetEnabled(target.ID, false); err != nil {
		t.Fatal(err)
	}
	cookie := start.Result().Cookies()[0]
	request := requestWithCookie(cookie, http.MethodGet, "/login")
	recorder := httptest.NewRecorder()
	server.LoginPage(recorder, request)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "Return to admin") {
		t.Fatal("disabled target stranded admin without a return control")
	}
	request = requestWithCookie(cookie, http.MethodPost, "/account/impersonation/stop")
	request.Header.Set("X-CSRF-Token", server.Auth.CSRFToken(request))
	recorder = httptest.NewRecorder()
	server.Auth.RequireImpersonation(server.Auth.RequireCSRF(http.HandlerFunc(server.StopImpersonation))).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther {
		t.Fatal("could not return after target was disabled")
	}
}

func TestNormalSessionCannotUseReturnAction(t *testing.T) {
	server := impersonationTestServer(t)
	request := authenticatedRequest(t, server, http.MethodPost, "/account/impersonation/stop", "reader", nil)
	request.Header.Set("X-CSRF-Token", server.Auth.CSRFToken(request))
	recorder := httptest.NewRecorder()
	server.Auth.RequireImpersonation(server.Auth.RequireCSRF(http.HandlerFunc(server.StopImpersonation))).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden || len(recorder.Result().Cookies()) != 0 {
		t.Fatal("normal user obtained a restored administrator session")
	}
}
