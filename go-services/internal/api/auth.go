package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"log"
	"net/http"
	"os"

	"github.com/gorilla/sessions"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/templates"
)

var (
	sessionSecret = loadSessionSecret()
	store         = newSessionStore(sessionSecret)
)

// newSessionStore sets the cookie flags itself, because the library's defaults
// let JavaScript read the cookie and send it with requests from other sites.
func newSessionStore(secret []byte) *sessions.CookieStore {
	s := sessions.NewCookieStore(secret)
	s.Options.HttpOnly = true // JavaScript can't read it, so an XSS bug can't steal it
	s.Options.Secure = true   // HTTPS only (browsers make an exception for localhost)
	// Lax: not sent when another site posts a form to us, but still sent when
	// someone follows a link here. Strict would make them look logged out.
	s.Options.SameSite = http.SameSiteLaxMode
	return s
}

// dbConn is set once at startup via SetDB so currentUser can look up the
// full user record (id, username, email) behind a session.
var dbConn *sql.DB

// SetDB must be called once at startup, before any request comes in.
func SetDB(db *sql.DB) {
	dbConn = db
}

func loadSessionSecret() []byte {
	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		// Fine for local dev; production must set SESSION_SECRET or every
		// session cookie is signed with a key anyone can read in git history.
		log.Println("WARNING: SESSION_SECRET not set, using an insecure default key")
		secret = "dev-only-insecure-key-change-me"
	}
	return []byte(secret)
}

// passwordFingerprint identifies a stored password hash without revealing it.
// Every session carries the fingerprint of the hash it was created with, and
// currentUser compares it with the one in the database. A new password gives a
// new hash, so all older sessions stop working at once.
//
// It is keyed with the session secret because cookies are signed but not
// encrypted: whoever holds the cookie can read it, and an unkeyed digest of a
// legacy MD5 hash could be guessed offline.
func passwordFingerprint(storedHash string) string {
	mac := hmac.New(sha256.New, sessionSecret)
	mac.Write([]byte("session password fingerprint:" + storedHash))
	return hex.EncodeToString(mac.Sum(nil))
}

// currentUser resolves the logged-in user (if any) from the session cookie,
// looking up the full record (including Username) from the database. It returns
// nil if the password has changed since the session was created.
func currentUser(r *http.Request) *templates.User {
	sess, err := store.Get(r, "session")
	if err != nil {
		return nil
	}

	email, ok := sess.Values["email"].(string)
	if !ok || email == "" {
		return nil
	}

	fingerprint, ok := sess.Values["password"].(string)
	if !ok {
		return nil // created before sessions carried a fingerprint
	}

	if dbConn == nil {
		return nil
	}

	var u templates.User
	var stored string
	err = dbConn.QueryRow(`SELECT id, username, email, password, must_change_password FROM users WHERE email = $1`, email).
		Scan(&u.ID, &u.Username, &u.Email, &stored, &u.MustChangePassword)
	if err != nil {
		return nil
	}
	if !hmac.Equal([]byte(fingerprint), []byte(passwordFingerprint(stored))) {
		return nil
	}
	return &u
}

// loginSession marks the request's session as authenticated for email and
// saves the cookie onto the response. storedHash is the password hash that is
// in the database now; the session ends when it changes.
func loginSession(w http.ResponseWriter, r *http.Request, email, storedHash string) error {
	sess, err := store.Get(r, "session")
	if err != nil {
		// store.Get returns a usable new session even on error (e.g. a
		// tampered/undecodable existing cookie); proceed with it.
		if sess == nil {
			return err
		}
	}

	sess.Values["email"] = email
	sess.Values["password"] = passwordFingerprint(storedHash)
	return sess.Save(r, w)
}

// logoutSession clears the current session's auth state.
func logoutSession(w http.ResponseWriter, r *http.Request) error {
	sess, err := store.Get(r, "session")
	if err != nil {
		if sess == nil {
			return err
		}
	}

	delete(sess.Values, "email")
	delete(sess.Values, "password")
	sess.Options.MaxAge = -1 // expire the cookie immediately
	return sess.Save(r, w)
}
