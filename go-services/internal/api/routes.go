package api

import (
	"database/sql"
	"encoding/json"
	"net/http"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/static"
)

func RegisterRoutes(mux *http.ServeMux, db *sql.DB) {
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static.FS)))

	mux.HandleFunc("GET /{$}", Root(db))

	mux.HandleFunc("GET /search", Root(db))

	mux.HandleFunc("GET /go", ClickHandler(db))

	mux.HandleFunc("GET /register", RegisterHandler)
	mux.HandleFunc("POST /api/register", RegisterSubmitHandler(db))

	mux.HandleFunc("GET /login", LoginHandler)
	mux.HandleFunc("POST /login", LoginSubmitHandler(db))
	mux.HandleFunc("POST /api/login", LoginSubmitHandler(db))

	mux.HandleFunc("GET /logout", LogoutHandler)
	mux.HandleFunc("GET /api/logout", APILogoutHandler)

	mux.HandleFunc("GET /change-password", ChangePasswordHandler)
	mux.HandleFunc("POST /change-password", ChangePasswordSubmitHandler(db))

	mux.HandleFunc("GET /weather", WeatherPage)
	mux.HandleFunc("GET /api/weather", Weather)

	mux.HandleFunc("GET /about", AboutHandler)
}

// LogoutHandler clears the current session and redirects to /login.
//
// @Summary  Logout page
// @Tags     pages
// @Success  303 {string} string "Session cleared, redirect to /login"
// @Router   /logout [get]
func LogoutHandler(w http.ResponseWriter, r *http.Request) {
	if err := logoutSession(w, r); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// AuthResponse is the JSON body of the auth API routes (see openapi.yaml).
type AuthResponse struct {
	StatusCode int    `json:"statusCode"`
	Message    string `json:"message"`
}

// APILogoutHandler clears the current session and answers with JSON instead
// of a redirect, for API clients.
//
// @Summary  Logout
// @Tags     auth
// @Produce  json
// @Success  200 {object} AuthResponse
// @Router   /api/logout [get]
func APILogoutHandler(w http.ResponseWriter, r *http.Request) {
	if err := logoutSession(w, r); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(AuthResponse{StatusCode: http.StatusOK, Message: "Logged out"})
}
