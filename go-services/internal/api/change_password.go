package api

import (
	"database/sql"
	"log"
	"net/http"

	"golang.org/x/crypto/bcrypt"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/templates"
)

const minPasswordLength = 8

var changePasswordTmpl = templates.Page("change_password.html")

type changePasswordPageData struct {
	templates.BaseData
	Error string
}

func renderChangePassword(w http.ResponseWriter, user *templates.User, msg string, status int) {
	data := changePasswordPageData{BaseData: templates.BaseData{User: user}, Error: msg}
	w.WriteHeader(status)
	if err := changePasswordTmpl.ExecuteTemplate(w, "layout.html", data); err != nil {
		log.Printf("change-password: render page: %v", err)
	}
}

// ChangePasswordHandler serves the change-password page (GET /change-password).
//
// @Summary     Change password page
// @Description Users flagged after the breach are sent here from every other page.
// @Tags        pages
// @Produce     html
// @Success     200 {string} string "HTML page"
// @Success     303 {string} string "Not logged in, redirect to /login"
// @Router      /change-password [get]
func ChangePasswordHandler(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	renderChangePassword(w, user, "", http.StatusOK)
}

// ChangePasswordSubmitHandler handles POST /change-password: verifies the
// current password, stores a bcrypt hash of the new one and clears the
// must_change_password flag. All other sessions of the user are logged out.
//
// @Summary  Change password
// @Tags     auth
// @Accept   x-www-form-urlencoded
// @Produce  html
// @Param    current_password formData string true "Current password"
// @Param    new_password     formData string true "New password"
// @Param    new_password2    formData string true "Must equal new_password"
// @Success  303 {string} string "Password changed, redirect to /search"
// @Failure  400 {string} string "Validation error (HTML page)"
// @Router   /change-password [post]
func ChangePasswordSubmitHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := currentUser(r)
		if user == nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}

		if err := parseInput(r); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}

		current := r.FormValue("current_password")
		newPassword := r.FormValue("new_password")
		newPassword2 := r.FormValue("new_password2")

		fail := func(msg string) {
			renderChangePassword(w, user, msg, http.StatusUnprocessableEntity)
		}

		var stored string
		if err := db.QueryRow(`SELECT password FROM users WHERE id = $1`, user.ID).Scan(&stored); err != nil {
			http.Error(w, "database error", http.StatusInternalServerError)
			return
		}

		switch {
		case !checkPassword(current, stored):
			fail("Current password is wrong.")
			return
		case len(newPassword) < minPasswordLength:
			fail("New password must be at least 8 characters.")
			return
		case newPassword != newPassword2:
			fail("New passwords do not match.")
			return
		case newPassword == current:
			fail("New password must be different from the old one.")
			return
		}

		hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		// Only replace the hash that was checked above. If the password was
		// changed or locked in the meantime, that must win.
		res, err := db.Exec(
			`UPDATE users SET password = $1, must_change_password = FALSE WHERE id = $2 AND password = $3`,
			string(hash), user.ID, stored,
		)
		if err != nil {
			http.Error(w, "database error", http.StatusInternalServerError)
			return
		}
		if n, err := res.RowsAffected(); err != nil {
			http.Error(w, "database error", http.StatusInternalServerError)
			return
		} else if n == 0 {
			fail("Your password was changed in the meantime. Log in again.")
			return
		}

		// The new hash ends every session made with the old one, including
		// this one, so give this browser a new session.
		if err := loginSession(w, r, user.Email, string(hash)); err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/search", http.StatusSeeOther)
	}
}
