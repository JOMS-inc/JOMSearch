package api

import (
	"database/sql"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Changing the password must log out every other session, and keep the browser
// that made the change logged in.
func TestPasswordChangeLogsOutOtherSessions(t *testing.T) {
	const oldPW, newPW = "made-up old password", "made-up new password"
	const loggedIn = "Log out [bob]"

	thisBrowser := newTestApp(t)
	otherJar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	otherBrowser := &testApp{srv: thisBrowser.srv, db: thisBrowser.db, client: &http.Client{Jar: otherJar}}

	thisBrowser.postForm(t, "/register", url.Values{
		"username": {"bob"}, "email": {"bob@example.com"}, "password": {oldPW}, "password2": {oldPW},
	})
	// A user who must not be affected by bob's change.
	otherUserJar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	otherUser := &testApp{srv: thisBrowser.srv, db: thisBrowser.db, client: &http.Client{Jar: otherUserJar}}
	otherUser.postForm(t, "/register", url.Values{
		"username": {"carol"}, "email": {"carol@example.com"}, "password": {oldPW}, "password2": {oldPW},
	})

	otherBrowser.postForm(t, "/login", url.Values{"username": {"bob"}, "password": {oldPW}})
	for name, b := range map[string]*testApp{"this browser": thisBrowser, "other browser": otherBrowser} {
		if _, body := b.get(t, "/search"); !strings.Contains(body, loggedIn) {
			t.Fatalf("%s is not logged in before the change", name)
		}
	}

	// A copy of this browser's cookie, as if it had been stolen.
	srvURL, err := url.Parse(thisBrowser.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	stolen := thisBrowser.client.Jar.Cookies(srvURL)
	if len(stolen) == 0 {
		t.Fatal("no session cookie to copy")
	}

	status, body := thisBrowser.postForm(t, "/change-password", url.Values{
		"current_password": {oldPW}, "new_password": {newPW}, "new_password2": {newPW},
	})
	if status != http.StatusOK || !strings.Contains(body, loggedIn) {
		t.Errorf("the browser that changed the password was logged out (status %d)", status)
	}

	if _, body := otherBrowser.get(t, "/search"); strings.Contains(body, "Log out") {
		t.Error("the other browser is still logged in")
	}
	// Without a session the form redirects to /login and changes nothing.
	if _, body := otherBrowser.postForm(t, "/change-password", url.Values{
		"current_password": {newPW}, "new_password": {"attacker password"}, "new_password2": {"attacker password"},
	}); !strings.Contains(body, "Log In") {
		t.Error("the other browser can still use the change-password form")
	}

	thiefJar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	thiefJar.SetCookies(srvURL, stolen)
	thief := &testApp{srv: thisBrowser.srv, db: thisBrowser.db, client: &http.Client{Jar: thiefJar}}
	if _, body := thief.get(t, "/search"); strings.Contains(body, "Log out") {
		t.Error("a copy of the old cookie still works")
	}

	if _, body := otherUser.get(t, "/search"); !strings.Contains(body, "Log out [carol]") {
		t.Error("another user was logged out")
	}

	// The other browser can log in again with the new password.
	if _, body := otherBrowser.postForm(t, "/login", url.Values{"username": {"bob"}, "password": {newPW}}); !strings.Contains(body, loggedIn) {
		t.Error("the other browser can't log in with the new password")
	}
}

// Cookies from before this feature only hold the email. They can't be tied to
// a password, so they must not count as logged in.
func TestSessionWithoutFingerprintIsRejected(t *testing.T) {
	newTestApp(t) // seeds the admin user and sets dbConn

	var email, stored string
	if err := dbConn.QueryRow(`SELECT email, password FROM users WHERE username = 'admin'`).Scan(&email, &stored); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	sess, err := store.Get(r, "session")
	if err != nil {
		t.Fatal(err)
	}
	sess.Values["email"] = email
	if user := currentUser(r); user != nil {
		t.Error("a session with only an email is accepted")
	}

	// With the right fingerprint the same session works.
	sess.Values["password"] = passwordFingerprint(stored)
	if user := currentUser(r); user == nil {
		t.Error("a session with a matching fingerprint is rejected")
	}
}

// The browser must keep the session cookie away from JavaScript, plain HTTP and
// requests that other sites make. This covers every place that sets the cookie.
func TestSessionCookieAttributes(t *testing.T) {
	const pw, newPW = "made-up password", "made-up new password"
	app := newTestApp(t)
	// Look at each response itself instead of following its redirect.
	app.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	steps := []struct {
		name, method, path string
		form               url.Values
		wantMaxAge         int
	}{
		{"register", http.MethodPost, "/register", url.Values{
			"username": {"bob"}, "email": {"bob@example.com"}, "password": {pw}, "password2": {pw},
		}, 30 * 24 * 60 * 60},
		{"login", http.MethodPost, "/login", url.Values{"username": {"bob"}, "password": {pw}}, 30 * 24 * 60 * 60},
		{"change password", http.MethodPost, "/change-password", url.Values{
			"current_password": {pw}, "new_password": {newPW}, "new_password2": {newPW},
		}, 30 * 24 * 60 * 60},
		{"logout", http.MethodGet, "/logout", nil, -1}, // -1: the browser deletes the cookie
	}
	for _, step := range steps {
		if step.name == "login" {
			// The login page only redirects someone who is already logged in.
			jar, err := cookiejar.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			app.client.Jar = jar
		}
		req, err := http.NewRequest(step.method, app.srv.URL+step.path, strings.NewReader(step.form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		_ = resp.Body.Close()

		cookies := resp.Cookies()
		if len(cookies) != 1 || cookies[0].Name != "session" {
			t.Fatalf("%s: status %d with %d cookies, want only the session cookie", step.name, resp.StatusCode, len(cookies))
		}
		c := cookies[0]
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
			t.Errorf("%s: HttpOnly %v, Secure %v, SameSite %v; want true, true, Lax (%v)",
				step.name, c.HttpOnly, c.Secure, c.SameSite, http.SameSiteLaxMode)
		}
		if c.Path != "/" || c.MaxAge != step.wantMaxAge {
			t.Errorf("%s: Path %q, MaxAge %d; want \"/\", %d", step.name, c.Path, c.MaxAge, step.wantMaxAge)
		}
	}
}

// raceWithLock runs request while another transaction has already set the
// user's password to newer but not committed yet. The request reads the old
// hash, waits for the row lock when it writes, and then sees the new value.
func raceWithLock(t *testing.T, conn *sql.DB, username, newer string, request func()) {
	t.Helper()
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.Exec(`UPDATE users SET password = $1 WHERE username = $2`, newer, username); err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := tx.QueryRow(`SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		request()
	}()

	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var waiting bool
		if err := conn.QueryRow(
			`SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY (pg_blocking_pids(pid)))`, pid,
		).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the request never tried to write the password")
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
}

// A login or password change that started with the old hash must not overwrite
// a password that was changed or locked while it ran.
func TestOldHashNeverOverwritesNewerPassword(t *testing.T) {
	const newer = "!changed-meanwhile"
	stored := func(app *testApp) (password string, flagged bool) {
		t.Helper()
		if err := app.db.QueryRow(
			`SELECT password, must_change_password FROM users WHERE username = 'admin'`,
		).Scan(&password, &flagged); err != nil {
			t.Fatal(err)
		}
		return password, flagged
	}

	// The seeded admin user has an MD5 hash of "password" and is flagged.
	login := url.Values{"username": {"admin"}, "password": {"password"}}

	t.Run("login upgrades the MD5 hash", func(t *testing.T) {
		app := newTestApp(t)
		var status int
		raceWithLock(t, app.db, "admin", newer, func() { status, _ = app.postForm(t, "/login", login) })
		if status != http.StatusUnauthorized {
			t.Errorf("login: status %d, want 401", status)
		}
		if password, _ := stored(app); password != newer {
			t.Error("login overwrote the newer password")
		}
	})

	t.Run("change password", func(t *testing.T) {
		app := newTestApp(t)
		app.postForm(t, "/login", login)
		var status int
		raceWithLock(t, app.db, "admin", newer, func() {
			status, _ = app.postForm(t, "/change-password", url.Values{
				"current_password": {"password"}, "new_password": {"made-up new password"}, "new_password2": {"made-up new password"},
			})
		})
		if status != http.StatusUnprocessableEntity {
			t.Errorf("change password: status %d, want 422", status)
		}
		if password, flagged := stored(app); password != newer || !flagged {
			t.Errorf("newer password overwritten: %v, still flagged: %v", password != newer, flagged)
		}
	})
}
