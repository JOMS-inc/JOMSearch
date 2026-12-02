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

// RegisterSubmitHandler handles the registration form submission
// (POST /api/register): validates input, hashes the password, creates
// the user, starts a session, and redirects to /search.
//
// @Summary     Register
// @Description Creates the user and logs them in. Also accepts a JSON object body.
// @Tags        auth
// @Accept      x-www-form-urlencoded,json
// @Produce     html
// @Param       username  formData string true "Username"
// @Param       email     formData string true "Email"
// @Param       password  formData string true "Password"
// @Param       password2 formData string true "Must equal password"
// @Success     303 {string} string "Registered and logged in, redirect to /search"
// @Failure     400 {string} string "bad form"
// @Failure     409 {string} string "Username or email already taken (HTML page)"
// @Failure     422 {string} string "Missing fields or passwords differ (HTML page)"
// @Router      /api/register [post]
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

		username := strings.TrimSpace(r.FormValue("username"))
		email := strings.TrimSpace(r.FormValue("email"))
		password := r.FormValue("password")
		password2 := r.FormValue("password2")

		renderErr := func(msg string, status int) {
			data := registerPageData{
				Error:    msg,
				Username: username,
				Email:    email,
			}
			w.WriteHeader(status)
			if err := registerTmpl.ExecuteTemplate(w, "layout.html", data); err != nil {
				log.Printf("register: render error page: %v", err)
			}
		}

		if username == "" || email == "" || password == "" {
			metrics.Registrations.WithLabelValues("invalid").Inc()
			renderErr("All fields are required.", http.StatusUnprocessableEntity)
			return
		}
		if password != password2 {
			metrics.Registrations.WithLabelValues("invalid").Inc()
			renderErr("Passwords do not match.", http.StatusUnprocessableEntity)
			return
		}

		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		_, err = db.Exec(
			`INSERT INTO users (username, email, password) VALUES ($1, $2, $3)`,
			username, email, string(hash),
		)
		if err != nil {
			// 23505 is Postgres' error code for a UNIQUE constraint violation.
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				metrics.Registrations.WithLabelValues("taken").Inc()
				renderErr("Username or email already taken.", http.StatusConflict)
				return
			}
			http.Error(w, "database error", http.StatusInternalServerError)
			return
		}

		if err := loginSession(w, r, email); err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		metrics.Registrations.WithLabelValues("success").Inc()

		http.Redirect(w, r, "/search", http.StatusSeeOther)
	}
}
