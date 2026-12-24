package api

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/metrics"
	"github.com/JOMS-inc/JOMSearch/go-services/internal/templates"
)

var registerTmpl = templates.Page("register.html")

type registerPageData struct {
	templates.BaseData
	Error    string
	Username string
	Email    string
}

// RegisterHandler serves the registration page (GET /register).
//
// @Summary  Registration page
// @Tags     pages
// @Produce  html
// @Success  200 {string} string "HTML page"
// @Success  303 {string} string "Already logged in, redirect to /search"
// @Router   /register [get]
func RegisterHandler(w http.ResponseWriter, r *http.Request) {
	if user := currentUser(r); user != nil {
		http.Redirect(w, r, "/search", http.StatusSeeOther)
		return
	}

	data := registerPageData{}

	if err := registerTmpl.ExecuteTemplate(w, "layout.html", data); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

// registerInput is what both registration routes read from the request.
type registerInput struct {
	username, email, password, password2 string
	// hasPassword2 is false when the client did not send password2 at all.
	// The course API spec makes it optional; the HTML form always sends it.
	hasPassword2 bool
}

func readRegisterInput(r *http.Request) registerInput {
	_, has2 := r.Form["password2"]
	return registerInput{
		username:     strings.TrimSpace(r.FormValue("username")),
		email:        strings.TrimSpace(r.FormValue("email")),
		password:     r.FormValue("password"),
		password2:    r.FormValue("password2"),
		hasPassword2: has2,
	}
}

// registerUser validates in, creates the user with a bcrypt hash and starts
// a session. It returns an HTTP status and a message for the user; 200 means
// the user was created and is logged in. The HTML and JSON routes share it
// and only differ in how they present the result.
func registerUser(db *sql.DB, w http.ResponseWriter, r *http.Request, in registerInput) (int, string) {
	if in.username == "" || in.email == "" || in.password == "" {
		metrics.Registrations.WithLabelValues("invalid").Inc()
		return http.StatusUnprocessableEntity, "All fields are required."
	}
	if in.hasPassword2 && in.password != in.password2 {
		metrics.Registrations.WithLabelValues("invalid").Inc()
		return http.StatusUnprocessableEntity, "Passwords do not match."
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(in.password), bcrypt.DefaultCost)
	if err != nil {
		return http.StatusInternalServerError, "internal error"
	}

	_, err = db.Exec(
		`INSERT INTO users (username, email, password) VALUES ($1, $2, $3)`,
		in.username, in.email, string(hash),
	)
	if err != nil {
		// 23505 is Postgres' error code for a UNIQUE constraint violation.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			metrics.Registrations.WithLabelValues("taken").Inc()
			return http.StatusConflict, "Username or email already taken."
		}
		return http.StatusInternalServerError, "database error"
	}

	if err := loginSession(w, r, in.email, string(hash)); err != nil {
		return http.StatusInternalServerError, "internal error"
	}
	metrics.Registrations.WithLabelValues("success").Inc()
	return http.StatusOK, "Registered and logged in."
}

// RegisterSubmitHandler handles the registration form (POST /register) and
// redirects to /search, or shows the form again with the error.
//
// @Summary  Register (HTML form)
// @Tags     pages
// @Accept   x-www-form-urlencoded
// @Produce  html
// @Param    username  formData string true "Username"
// @Param    email     formData string true "Email"
// @Param    password  formData string true "Password"
// @Param    password2 formData string true "Must equal password"
// @Success  303 {string} string "Registered and logged in, redirect to /search"
// @Failure  409 {string} string "Username or email already taken (HTML page)"
// @Failure  422 {string} string "Missing fields or passwords differ (HTML page)"
// @Router   /register [post]
func RegisterSubmitHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if user := currentUser(r); user != nil {
			http.Redirect(w, r, "/search", http.StatusSeeOther)
			return
		}
		if err := parseInput(r); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}

		in := readRegisterInput(r)
		status, msg := registerUser(db, w, r, in)
		switch {
		case status == http.StatusOK:
			http.Redirect(w, r, "/search", http.StatusSeeOther)
		case status >= 500:
			http.Error(w, msg, status)
		default:
			w.WriteHeader(status)
			data := registerPageData{Error: msg, Username: in.username, Email: in.email}
			if err := registerTmpl.ExecuteTemplate(w, "layout.html", data); err != nil {
				log.Printf("register: render error page: %v", err)
			}
		}
	}
}

// RegisterAPIHandler is the JSON version of the registration route.
//
// @Summary     Register
// @Description Creates the user and logs them in (sets the session cookie). Accepts a form or a JSON object body. password2 is optional, but must equal password when sent.
// @Tags        auth
// @Accept      x-www-form-urlencoded,json
// @Produce     json
// @Param       username  formData string true  "Username"
// @Param       email     formData string true  "Email"
// @Param       password  formData string true  "Password"
// @Param       password2 formData string false "Must equal password"
// @Success     200 {object} AuthResponse
// @Failure     409 {object} AuthResponse "Username or email already taken"
// @Failure     422 {object} AuthResponse "Missing fields, passwords differ or unreadable body"
// @Failure     500 {object} AuthResponse
// @Router      /api/register [post]
func RegisterAPIHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := parseInput(r); err != nil {
			writeAuthJSON(w, http.StatusUnprocessableEntity, "Request body must be a form or a JSON object.")
			return
		}
		status, msg := registerUser(db, w, r, readRegisterInput(r))
		writeAuthJSON(w, status, msg)
	}
}
