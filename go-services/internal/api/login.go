package api

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"log"
	"net/http"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/metrics"
	"github.com/JOMS-inc/JOMSearch/go-services/internal/templates"
)

var loginTmpl = templates.Page("login.html")

type loginPageData struct {
	templates.BaseData
	Error    string
	Username string
}

// LoginHandler serves the login page (GET /login).
//
// @Summary  Login page
// @Tags     pages
// @Produce  html
// @Success  200 {string} string "HTML page"
// @Router   /login [get]
func LoginHandler(w http.ResponseWriter, r *http.Request) {
	if user := currentUser(r); user != nil {
		http.Redirect(w, r, "/search", http.StatusSeeOther)
		return
	}

	data := loginPageData{}

	if err := loginTmpl.ExecuteTemplate(w, "layout.html", data); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

// loginUser checks the credentials and starts a session. It returns an HTTP
// status and a message; 200 means logged in. mustChange is true for users
// exposed in the breach, who must change password before anything else.
// The HTML and JSON routes share it.
func loginUser(db *sql.DB, w http.ResponseWriter, r *http.Request, username, password string) (status int, msg string, mustChange bool) {
	fail := func(status int, msg string) (int, string, bool) {
		metrics.Logins.WithLabelValues("failure").Inc()
		return status, msg, false
	}

	if username == "" || password == "" {
		return fail(http.StatusUnprocessableEntity, "Username and password are required.")
	}

	var id int64
	var email, stored string
	err := db.QueryRow(`SELECT id, email, password, must_change_password FROM users WHERE username = $1`, username).
		Scan(&id, &email, &stored, &mustChange)
	if err == sql.ErrNoRows {
		return fail(http.StatusUnauthorized, "Invalid username or password.")
	} else if err != nil {
		return http.StatusInternalServerError, "database error", false
	}

	if !checkPassword(password, stored) {
		return fail(http.StatusUnauthorized, "Invalid username or password.")
	}

	// Legacy MD5 rows (e.g. the seeded admin user) get silently upgraded
	// to bcrypt the first time they successfully log in.
	if looksLikeMD5(stored) {
		stored, err = upgradeLegacyHash(db, id, password, stored)
		if err != nil {
			return http.StatusInternalServerError, "database error", false
		}
		if !checkPassword(password, stored) {
			return fail(http.StatusUnauthorized, "Invalid username or password.")
		}
	}

	if err := loginSession(w, r, email, stored); err != nil {
		return http.StatusInternalServerError, "internal error", false
	}
	metrics.Logins.WithLabelValues("success").Inc()

	if mustChange {
		return http.StatusOK, "Logged in. You must change your password before using the site.", true
	}
	return http.StatusOK, "Logged in.", false
}

// upgradeLegacyHash replaces a legacy MD5 hash that password was just checked
// against with a bcrypt hash, and returns the hash that is in the database
// afterwards. If the password was changed or locked in the meantime, nothing
// is written and that newer value is returned, so the caller must check it.
func upgradeLegacyHash(db *sql.DB, id int64, password, stored string) (string, error) {
	newHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		log.Printf("login: upgrade password hash for user %d: %v", id, err)
		return stored, nil // the MD5 hash still works; try again next time
	}
	res, err := db.Exec(`UPDATE users SET password = $1 WHERE id = $2 AND password = $3`, string(newHash), id, stored)
	if err != nil {
		log.Printf("login: upgrade password hash for user %d: %v", id, err)
		return stored, nil
	}
	if n, err := res.RowsAffected(); err != nil {
		return "", err
	} else if n == 1 {
		return string(newHash), nil
	}
	var current string
	err = db.QueryRow(`SELECT password FROM users WHERE id = $1`, id).Scan(&current)
	return current, err
}

// LoginSubmitHandler handles the login form (POST /login) and redirects to
// /search, or shows the form again with the error.
//
// @Summary     Login (HTML form)
// @Description Legacy MD5 password hashes are upgraded to bcrypt on success.
// @Tags        pages
// @Accept      x-www-form-urlencoded
// @Produce     html
// @Param       username formData string true "Username"
// @Param       password formData string true "Password"
// @Success     303 {string} string "Logged in, redirect to /search (or /change-password)"
// @Failure     401 {string} string "Invalid credentials or missing fields (HTML page)"
// @Router      /login [post]
func LoginSubmitHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if user := currentUser(r); user != nil {
			http.Redirect(w, r, "/search", http.StatusSeeOther)
			return
		}
		if err := parseInput(r); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}

		username := strings.TrimSpace(r.FormValue("username"))
		status, msg, mustChange := loginUser(db, w, r, username, r.FormValue("password"))
		switch {
		case status == http.StatusOK && mustChange:
			http.Redirect(w, r, "/change-password", http.StatusSeeOther)
		case status == http.StatusOK:
			http.Redirect(w, r, "/search", http.StatusSeeOther)
		case status >= 500:
			http.Error(w, msg, status)
		default:
			w.WriteHeader(http.StatusUnauthorized)
			data := loginPageData{Error: msg, Username: username}
			if err := loginTmpl.ExecuteTemplate(w, "layout.html", data); err != nil {
				log.Printf("login: render error page: %v", err)
			}
		}
	}
}

// LoginAPIHandler is the JSON version of the login route.
//
// @Summary     Login
// @Description Sets the session cookie on success. Legacy MD5 password hashes are upgraded to bcrypt. Accepts a form or a JSON object body.
// @Tags        auth
// @Accept      x-www-form-urlencoded,json
// @Produce     json
// @Param       username formData string true "Username"
// @Param       password formData string true "Password"
// @Success     200 {object} AuthResponse
// @Failure     401 {object} AuthResponse "Invalid username or password"
// @Failure     422 {object} AuthResponse "Missing fields or unreadable body"
// @Failure     500 {object} AuthResponse
// @Router      /api/login [post]
func LoginAPIHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := parseInput(r); err != nil {
			writeAuthJSON(w, http.StatusUnprocessableEntity, "Request body must be a form or a JSON object.")
			return
		}
		status, msg, _ := loginUser(db, w, r, strings.TrimSpace(r.FormValue("username")), r.FormValue("password"))
		writeAuthJSON(w, status, msg)
	}
}

// looksLikeMD5 reports whether stored is a bare 32-char hex string, the
// format used by the old seed data (e.g. the 'admin' user's password).
func looksLikeMD5(stored string) bool {
	if len(stored) != 32 {
		return false
	}
	_, err := hex.DecodeString(stored)
	return err == nil
}

// checkPassword verifies password against stored, which may be either a
// bcrypt hash (new rows) or a legacy bare MD5 hex digest (old seed data).
//
// SECURITY NOTE: MD5 is cryptographically broken and must never be used for
// new password storage — bcrypt.GenerateFromPassword (see register.go) is
// the only path that creates new rows, so this branch only ever runs
// against pre-existing legacy data (e.g. the seeded 'admin' row) that
// predates this codebase using bcrypt. LoginSubmitHandler rewrites the row
// to a bcrypt hash immediately after a successful legacy match, so this
// branch is self-eliminating: once every row has logged in once, it is
// dead code and should be deleted.
func checkPassword(password, stored string) bool {
	if looksLikeMD5(stored) {
		sum := md5.Sum([]byte(password)) // #nosec G401 -- legacy hash verification only, see note above; never used to create new hashes
		return hex.EncodeToString(sum[:]) == stored
	}
	return bcrypt.CompareHashAndPassword([]byte(stored), []byte(password)) == nil
}
