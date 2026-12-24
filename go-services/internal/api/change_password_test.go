package api

import (
	"crypto/md5"
	"encoding/hex"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/db"
)

// Tests for the forced password change and for accounts locked by migration 3.
// All users and passwords here are made up.

const oldPassword = "made-up old password"

// addUser inserts a user whose password is oldPassword, stored as bcrypt.
func (a *testApp) addUser(t *testing.T, id int, username string, flagged bool) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(oldPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a.addUserWithHash(t, id, username, string(hash), flagged)
}

func (a *testApp) addUserWithHash(t *testing.T, id int, username, hash string, flagged bool) {
	t.Helper()
	if _, err := a.db.Exec(
		`INSERT INTO users (id, username, email, password, must_change_password) VALUES ($1, $2, $3, $4, $5)`,
		id, username, username+"@example.com", hash, flagged,
	); err != nil {
		t.Fatal(err)
	}
}

// newBrowser returns the same app with an empty cookie jar, like a second browser.
func (a *testApp) newBrowser(t *testing.T) *testApp {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &testApp{srv: a.srv, db: a.db, client: &http.Client{Jar: jar}}
}

// login posts the login form and returns the status and the path of the page
// the user ends up on after redirects.
func (a *testApp) login(t *testing.T, username, password string) (int, string) {
	t.Helper()
	return a.postFormPath(t, "/login", url.Values{"username": {username}, "password": {password}})
}

func (a *testApp) postFormPath(t *testing.T, path string, form url.Values) (int, string) {
	t.Helper()
	resp, err := a.client.PostForm(a.srv.URL+path, form)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Request.URL.Path
}

func (a *testApp) getPath(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := a.client.Get(a.srv.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Request.URL.Path
}

func (a *testApp) mustLogin(t *testing.T, username, password, wantPath string) {
	t.Helper()
	if status, path := a.login(t, username, password); status != http.StatusOK || path != wantPath {
		t.Fatalf("login as %s: status %d on %s, want 200 on %s", username, status, path, wantPath)
	}
}

// credentials returns the stored password and the must_change_password flag.
func (a *testApp) credentials(t *testing.T, username string) (stored string, flagged bool) {
	t.Helper()
	if err := a.db.QueryRow(
		`SELECT password, must_change_password FROM users WHERE username = $1`, username,
	).Scan(&stored, &flagged); err != nil {
		t.Fatal(err)
	}
	return stored, flagged
}

func changeForm(current, newPassword, repeat string) url.Values {
	return url.Values{"current_password": {current}, "new_password": {newPassword}, "new_password2": {repeat}}
}

func TestFlaggedUserOnlyReachesChangePassword(t *testing.T) {
	app := newTestApp(t)
	app.addUser(t, 500, "flagged", true)
	app.addUser(t, 501, "normal", false)
	app.mustLogin(t, "flagged", oldPassword, "/change-password")

	for _, path := range []string{"/", "/search?q=go", "/api/search?q=go", "/about", "/weather", "/api/weather", "/login", "/register", "/go"} {
		if status, got := app.getPath(t, path); status != http.StatusOK || got != "/change-password" {
			t.Errorf("GET %s: status %d on %s, want 200 on /change-password", path, status, got)
		}
	}
	for _, path := range []string{"/health", "/static/style.css"} {
		if status, got := app.getPath(t, path); status != http.StatusOK || got != path {
			t.Errorf("GET %s: status %d on %s, want 200 on the same path", path, status, got)
		}
	}
	if _, got := app.getPath(t, "/logout"); got != "/login" {
		t.Errorf("GET /logout ended on %s, want /login", got)
	}

	// The same pages stay open for a user who is not flagged.
	normal := app.newBrowser(t)
	normal.mustLogin(t, "normal", oldPassword, "/search")
	if status, got := normal.getPath(t, "/about"); status != http.StatusOK || got != "/about" {
		t.Errorf("normal user, GET /about: status %d on %s", status, got)
	}
}

func TestChangePasswordRejectsBadInput(t *testing.T) {
	app := newTestApp(t)
	app.addUser(t, 500, "flagged", true)
	app.mustLogin(t, "flagged", oldPassword, "/change-password")
	before, _ := app.credentials(t, "flagged")

	tests := []struct {
		name    string
		form    url.Values
		message string
	}{
		{"wrong current password", changeForm("wrong", "new password 1", "new password 1"), "Current password is wrong."},
		{"empty form", url.Values{}, "Current password is wrong."},
		{"too short", changeForm(oldPassword, "seven77", "seven77"), "New password must be at least 8 characters."},
		{"not repeated correctly", changeForm(oldPassword, "new password 1", "new password 2"), "New passwords do not match."},
		{"same as the old one", changeForm(oldPassword, oldPassword, oldPassword), "New password must be different from the old one."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := app.postForm(t, "/change-password", tt.form)
			if status != http.StatusUnprocessableEntity {
				t.Errorf("status = %d, want 422", status)
			}
			if !strings.Contains(body, tt.message) {
				t.Errorf("page does not show %q", tt.message)
			}
			if stored, flagged := app.credentials(t, "flagged"); stored != before || !flagged {
				t.Errorf("password changed: %v, still flagged: %v; want no change", stored != before, flagged)
			}
		})
	}
}

func TestChangePasswordRequiresLogin(t *testing.T) {
	app := newTestApp(t)
	if _, got := app.getPath(t, "/change-password"); got != "/login" {
		t.Errorf("GET ended on %s, want /login", got)
	}
	if _, got := app.postFormPath(t, "/change-password", changeForm(oldPassword, "new password 1", "new password 1")); got != "/login" {
		t.Errorf("POST ended on %s, want /login", got)
	}
}

func TestChangePasswordReplacesOldPassword(t *testing.T) {
	const newPassword = "made-up new password"
	app := newTestApp(t)
	app.addUser(t, 500, "flagged", true)
	app.mustLogin(t, "flagged", oldPassword, "/change-password")

	status, path := app.postFormPath(t, "/change-password", changeForm(oldPassword, newPassword, newPassword))
	if status != http.StatusOK || path != "/search" {
		t.Fatalf("change password: status %d on %s, want 200 on /search", status, path)
	}
	if _, flagged := app.credentials(t, "flagged"); flagged {
		t.Error("user is still flagged after changing password")
	}

	if status, path := app.newBrowser(t).login(t, "flagged", oldPassword); status != http.StatusUnauthorized || path != "/login" {
		t.Errorf("old password: status %d on %s, want 401 on /login", status, path)
	}
	app.newBrowser(t).mustLogin(t, "flagged", newPassword, "/search")
}

// TestLockedAccountRejectsLeakedPassword plays the takeover: someone knows the
// password behind a leaked MD5 hash and may already be logged in with it.
func TestLockedAccountRejectsLeakedPassword(t *testing.T) {
	const attackerPassword = "attacker password"
	app := newTestApp(t)
	sum := md5.Sum([]byte(oldPassword))
	leaked := hex.EncodeToString(sum[:])
	// Ids 3 and 4 are among the 9 leaked accounts that migration 3 locks.
	app.addUserWithHash(t, 3, "active", leaked, true)
	app.addUserWithHash(t, 4, "dormant", leaked, true)
	app.addUser(t, 500, "other", true) // flagged, but not one of the leaked accounts

	// Before the lock the leaked password works, so the checks below prove
	// that the migration is what stops it.
	app.mustLogin(t, "active", oldPassword, "/change-password")

	// Run migration 3 on these users.
	if _, err := app.db.Exec(`DELETE FROM goose_db_version WHERE version_id >= 3`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(app.db); err != nil {
		t.Fatal(err)
	}

	for _, username := range []string{"active", "dormant"} {
		stored, flagged := app.credentials(t, username)
		if !flagged {
			t.Errorf("%s is no longer flagged", username)
		}
		if looksLikeMD5(stored) {
			t.Errorf("%s: locked value looks like an MD5 hash", username)
		}
		if _, err := bcrypt.Cost([]byte(stored)); err == nil {
			t.Errorf("%s: locked value is a valid bcrypt hash", username)
		}
		// The leaked password, the leaked hash and the locked value itself.
		for _, password := range []string{oldPassword, leaked, stored} {
			if checkPassword(password, stored) {
				t.Errorf("%s: checkPassword accepts %q", username, password)
			}
			if status, path := app.newBrowser(t).login(t, username, password); status != http.StatusUnauthorized || path != "/login" {
				t.Errorf("%s, login form with %q: status %d on %s, want 401 on /login", username, password, status, path)
			}
		}
		status, _ := app.newBrowser(t).postJSON(t, "/api/login", `{"username":"`+username+`","password":"`+oldPassword+`"}`)
		if status != http.StatusUnauthorized {
			t.Errorf("%s, API login: status %d, want 401", username, status)
		}
	}

	// Other flagged users can still log in and must choose a new password.
	app.newBrowser(t).mustLogin(t, "other", oldPassword, "/change-password")

	// A session opened before the lock can't choose a new password either.
	locked, _ := app.credentials(t, "active")
	if _, path := app.postFormPath(t, "/change-password", changeForm(oldPassword, attackerPassword, attackerPassword)); path == "/search" {
		t.Error("an old session could change the password")
	}
	if stored, flagged := app.credentials(t, "active"); stored != locked || !flagged {
		t.Errorf("old session: stored password changed: %v, still flagged: %v; want no change", stored != locked, flagged)
	}
	if status, _ := app.newBrowser(t).login(t, "active", attackerPassword); status != http.StatusUnauthorized {
		t.Errorf("login with the attacker's password: status %d, want 401", status)
	}
}
