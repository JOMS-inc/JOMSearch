package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/metrics"
	"github.com/JOMS-inc/JOMSearch/go-services/internal/searchlog"
	"github.com/JOMS-inc/JOMSearch/go-services/internal/testdb"
)

// Integration tests: the real router, handlers, templates, sessions and a real
// (temporary, seeded) PostgreSQL schema, exercised over HTTP like a browser would.
//
// These tests don't use t.Parallel() because the session store and dbConn
// (see auth.go) are package-level globals shared by all handlers.

type testApp struct {
	srv    *httptest.Server
	db     *sql.DB
	client *http.Client
}

// newTestApp wires the app up the same way cmd/search-api/main.go does.
func newTestApp(t *testing.T) *testApp {
	t.Helper()
	conn := testdb.New(t)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})
	RegisterRoutes(mux, conn)
	RegisterSearchRoutes(mux, conn)
	SetDB(conn)

	srv := httptest.NewServer(RequirePasswordChange(mux))
	t.Cleanup(srv.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &testApp{srv: srv, db: conn, client: &http.Client{Jar: jar}}
}

// get fetches path and returns the status code and body.
func (a *testApp) get(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := a.client.Get(a.srv.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// postForm submits form to path (following the redirect, like a browser).
func (a *testApp) postForm(t *testing.T, path string, form url.Values) (int, string) {
	t.Helper()
	resp, err := a.client.PostForm(a.srv.URL+path, form)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestPagesRespond(t *testing.T) {
	app := newTestApp(t)

	tests := []struct {
		path     string
		contains string
	}{
		{"/health", "ok"},
		{"/", `id="search-input"`},
		{"/search", `id="search-input"`},
		{"/about", "Our mission"},
		{"/login", "Log In"},
		{"/register", "Sign Up"},
		{"/static/style.css", "div.page"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			status, body := app.get(t, tt.path)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			if !strings.Contains(body, tt.contains) {
				t.Errorf("body does not contain %q", tt.contains)
			}
		})
	}

	if status, _ := app.get(t, "/does-not-exist"); status != http.StatusNotFound {
		t.Errorf("unknown path: status = %d, want 404", status)
	}
}

func TestSearchAPI(t *testing.T) {
	app := newTestApp(t)

	tests := []struct {
		name      string
		query     string
		wantTitle []string
	}{
		{"english matches", "q=programming", []string{"Go (programming language)", "SQLite"}},
		{"defaults to english", "q=hovedstad", nil},
		{"danish with language=da", "q=hovedstad&language=da", []string{"København"}},
		{"no match", "q=zzzznotfound", nil},
		{"prefix match", "q=prog", []string{"Go (programming language)", "SQLite"}},
		{"matches title", "q=Go", []string{"Go (programming language)"}},
		{"case ignored", "q=K%C3%98BENHAVN&language=da", []string{"København"}},
		{"FTS syntax is treated as text", `q=%22NOT*%28`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := app.get(t, "/api/search?"+tt.query)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			var got SearchResponse
			if err := json.Unmarshal([]byte(body), &got); err != nil {
				t.Fatalf("invalid JSON %q: %v", body, err)
			}
			if got.Data == nil {
				t.Fatalf(`body %q has no "data" list`, body)
			}
			if len(got.Data) != len(tt.wantTitle) {
				t.Fatalf("got %d results, want %d: %+v", len(got.Data), len(tt.wantTitle), got.Data)
			}
			for i, title := range tt.wantTitle {
				if got.Data[i].Title != title {
					t.Errorf("result %d title = %q, want %q", i, got.Data[i].Title, title)
				}
			}
		})
	}
}

// The course API spec makes q required: a missing or blank q is a 422.
func TestSearchAPIRequiresQuery(t *testing.T) {
	app := newTestApp(t)
	for _, q := range []string{"", "?q=", "?q=%20%20", "?language=da"} {
		status, body := app.get(t, "/api/search"+q)
		if status != http.StatusUnprocessableEntity {
			t.Errorf("%q: status = %d, want 422", q, status)
		}
		var got AuthResponse
		if err := json.Unmarshal([]byte(body), &got); err != nil || got.StatusCode != 422 || got.Message == "" {
			t.Errorf("%q: body = %q, want a RequestValidationError", q, body)
		}
	}
}

func TestSearchPageShowsResults(t *testing.T) {
	app := newTestApp(t)
	status, body := app.get(t, "/?q=SQLite")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	// Results link through /go (click tracking), which must redirect to the page.
	m := regexp.MustCompile(`class="search-result-title" href="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("search page has no result link")
	}
	href := html.UnescapeString(m[1])
	if !strings.HasPrefix(href, "/go?") || !strings.Contains(href, "rank=1") {
		t.Fatalf("result href = %q, want /go?...&rank=1", href)
	}
	if loc := app.redirectTarget(t, href); loc != "https://en.wikipedia.org/wiki/SQLite" {
		t.Errorf("/go redirects to %q, want the SQLite page", loc)
	}
}

// redirectTarget GETs path without following redirects and returns Location.
func (a *testApp) redirectTarget(t *testing.T, path string) string {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(a.srv.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("GET %s: status = %d, want 302", path, resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

func TestClickCountsAndRefusesUnknownURLs(t *testing.T) {
	app := newTestApp(t)
	clicks := metrics.ResultClicks.WithLabelValues("en", "1")
	before := testutil.ToFloat64(clicks)

	target := "https://en.wikipedia.org/wiki/SQLite"
	if loc := app.redirectTarget(t, "/go?rank=1&url="+url.QueryEscape(target)); loc != target {
		t.Errorf("Location = %q, want %q", loc, target)
	}
	if got := testutil.ToFloat64(clicks) - before; got != 1 {
		t.Errorf("clicks increased by %v, want 1", got)
	}

	// Not in the pages table: must not redirect (no open redirect).
	status, _ := app.get(t, "/go?rank=1&url="+url.QueryEscape("https://evil.example"))
	if status != http.StatusBadRequest {
		t.Errorf("unknown url: status = %d, want 400", status)
	}
}

func TestSearchCountsOutcome(t *testing.T) {
	app := newTestApp(t)
	hits := metrics.Searches.WithLabelValues("en", "api", "hit")
	zero := metrics.Searches.WithLabelValues("en", "api", "zero")
	h0, z0 := testutil.ToFloat64(hits), testutil.ToFloat64(zero)

	app.get(t, "/api/search?q=SQLite")
	app.get(t, "/api/search?q=qwxzzy")

	if got := testutil.ToFloat64(hits) - h0; got != 1 {
		t.Errorf("hit searches increased by %v, want 1", got)
	}
	if got := testutil.ToFloat64(zero) - z0; got != 1 {
		t.Errorf("zero-result searches increased by %v, want 1", got)
	}
}

func TestRegisterLoginLogoutFlow(t *testing.T) {
	app := newTestApp(t)

	// Register: should create the user, log in and land on the search page.
	status, body := app.postForm(t, "/register", url.Values{
		"username": {"alice"}, "email": {"alice@example.com"},
		"password": {"pw123456"}, "password2": {"pw123456"},
	})
	if status != http.StatusOK || !strings.Contains(body, "Log out [alice]") {
		t.Fatalf("after register: status %d, logged-in nav missing", status)
	}

	// The password is stored as a bcrypt hash, never in plain text.
	var stored string
	if err := app.db.QueryRow(`SELECT password FROM users WHERE username = 'alice'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "$2") {
		t.Errorf("stored password %q is not a bcrypt hash", stored)
	}

	// Logout: the session is cleared.
	if _, body := app.get(t, "/logout"); strings.Contains(body, "Log out") {
		t.Fatal("still logged in after logout")
	}

	// Log back in with the same credentials.
	status, body = app.postForm(t, "/login", url.Values{"username": {"alice"}, "password": {"pw123456"}})
	if status != http.StatusOK || !strings.Contains(body, "Log out [alice]") {
		t.Fatalf("after login: status %d, logged-in nav missing", status)
	}
}

// postJSON sends body as JSON to path and decodes an AuthResponse.
func (a *testApp) postJSON(t *testing.T, path, body string) (int, AuthResponse) {
	t.Helper()
	resp, err := a.client.Post(a.srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("POST %s: Content-Type = %q, want application/json", path, ct)
	}
	var got AuthResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("POST %s: response is not an AuthResponse: %v", path, err)
	}
	if got.StatusCode != resp.StatusCode {
		t.Errorf("POST %s: body statusCode %d != HTTP status %d", path, got.StatusCode, resp.StatusCode)
	}
	return resp.StatusCode, got
}

// The API routes answer with JSON (AuthResponse) as in the course spec,
// and still log the user in through the session cookie.
func TestAuthAPI(t *testing.T) {
	app := newTestApp(t)

	// password2 is optional in the API.
	status, got := app.postJSON(t, "/api/register", `{"username":"bob","email":"bob@example.com","password":"pw"}`)
	if status != http.StatusOK {
		t.Fatalf("register: status %d, message %q", status, got.Message)
	}
	if _, body := app.get(t, "/"); !strings.Contains(body, "Log out [bob]") {
		t.Fatal("not logged in after /api/register")
	}
	app.get(t, "/api/logout")

	status, got = app.postJSON(t, "/api/login", `{"username":"bob","password":"pw"}`)
	if status != http.StatusOK {
		t.Fatalf("login: status %d, message %q", status, got.Message)
	}
	if _, body := app.get(t, "/"); !strings.Contains(body, "Log out [bob]") {
		t.Fatal("not logged in after /api/login")
	}
	app.get(t, "/api/logout")

	errorCases := []struct {
		name, path, body string
		want             int
	}{
		{"register duplicate", "/api/register", `{"username":"bob","email":"bob@example.com","password":"pw"}`, http.StatusConflict},
		{"register missing email", "/api/register", `{"username":"x","password":"pw"}`, http.StatusUnprocessableEntity},
		{"register passwords differ", "/api/register", `{"username":"x","email":"x@example.com","password":"a","password2":"b"}`, http.StatusUnprocessableEntity},
		{"register bad JSON", "/api/register", `{`, http.StatusUnprocessableEntity},
		{"login wrong password", "/api/login", `{"username":"bob","password":"nope"}`, http.StatusUnauthorized},
		{"login unknown user", "/api/login", `{"username":"ghost","password":"x"}`, http.StatusUnauthorized},
		{"login missing password", "/api/login", `{"username":"bob"}`, http.StatusUnprocessableEntity},
	}
	for _, tt := range errorCases {
		t.Run(tt.name, func(t *testing.T) {
			if status, got := app.postJSON(t, tt.path, tt.body); status != tt.want || got.Message == "" {
				t.Errorf("status %d message %q, want %d with a message", status, got.Message, tt.want)
			}
		})
	}
}

func TestAPILogout(t *testing.T) {
	app := newTestApp(t)
	app.postForm(t, "/register", url.Values{
		"username": {"erin"}, "email": {"erin@example.com"},
		"password": {"pw"}, "password2": {"pw"},
	})

	status, body := app.get(t, "/api/logout")
	if status != http.StatusOK || !strings.Contains(body, `"message":"Logged out"`) {
		t.Fatalf("/api/logout: status %d, body %q", status, body)
	}
	if _, body := app.get(t, "/"); strings.Contains(body, "Log out") {
		t.Fatal("still logged in after /api/logout")
	}
}

func TestRegisterErrors(t *testing.T) {
	app := newTestApp(t)
	valid := url.Values{
		"username": {"carol"}, "email": {"carol@example.com"},
		"password": {"pw"}, "password2": {"pw"},
	}
	app.postForm(t, "/register", valid)
	app.get(t, "/logout")

	tests := []struct {
		name       string
		form       url.Values
		wantStatus int
		wantMsg    string
	}{
		{"missing fields", url.Values{"username": {"dave"}}, http.StatusUnprocessableEntity, "All fields are required."},
		{"passwords differ", url.Values{
			"username": {"dave"}, "email": {"dave@example.com"},
			"password": {"a"}, "password2": {"b"},
		}, http.StatusUnprocessableEntity, "Passwords do not match."},
		{"duplicate user", valid, http.StatusConflict, "Username or email already taken."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := app.postForm(t, "/register", tt.form)
			if status != tt.wantStatus {
				t.Errorf("status = %d, want %d", status, tt.wantStatus)
			}
			if !strings.Contains(body, tt.wantMsg) {
				t.Errorf("body does not contain %q", tt.wantMsg)
			}
		})
	}
}

func TestLoginErrors(t *testing.T) {
	app := newTestApp(t)

	tests := []struct {
		name string
		form url.Values
		msg  string
	}{
		{"missing password", url.Values{"username": {"admin"}}, "Username and password are required."},
		{"wrong password", url.Values{"username": {"admin"}, "password": {"nope"}}, "Invalid username or password."},
		{"unknown user", url.Values{"username": {"ghost"}, "password": {"x"}}, "Invalid username or password."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := app.postForm(t, "/login", tt.form)
			if status != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", status)
			}
			if !strings.Contains(body, tt.msg) {
				t.Errorf("body does not contain %q", tt.msg)
			}
		})
	}
}

func TestLegacyMD5LoginUpgradesHash(t *testing.T) {
	app := newTestApp(t)

	// The seeded admin user (internal/testdb) has an MD5 hash of "password".
	status, body := app.postForm(t, "/login", url.Values{"username": {"admin"}, "password": {"password"}})
	if status != http.StatusOK || !strings.Contains(body, "Log out [admin]") {
		t.Fatalf("legacy login failed: status %d", status)
	}

	var stored string
	if err := app.db.QueryRow(`SELECT password FROM users WHERE username = 'admin'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "$2") {
		t.Errorf("admin hash was not upgraded to bcrypt, got %q", stored)
	}
}

// TestSearchUsesFullTextIndex makes sure the search can use the GIN index
// on pages.search instead of reading every page.
//
// With only a few test rows Postgres would rightly prefer reading the whole
// table (it is faster than using an index for 3 rows), so sequential scans
// are switched off for this one connection to see whether the index fits.
func TestSearchUsesFullTextIndex(t *testing.T) {
	conn := testdb.New(t)
	ctx := context.Background()
	c, err := conn.Conn(ctx) // one connection, so SET applies to the EXPLAIN
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck // returns the connection to the pool

	if _, err := c.ExecContext(ctx, `SET enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	rows, err := c.QueryContext(ctx, `EXPLAIN
		SELECT url FROM pages, to_tsquery('english', 'go:*') AS q
		WHERE language = 'en' AND search @@ q`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	got := strings.Join(plan, "\n")
	if !strings.Contains(got, "pages_search_idx") {
		t.Errorf("search does not use the GIN index, plan:\n%s", got)
	}
}

// TestSearchIsLogged checks that a search writes one line to the search log,
// with the result count the crawler uses to find missing content.
func TestSearchIsLogged(t *testing.T) {
	app := newTestApp(t)
	var buf bytes.Buffer
	SetSearchLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { SetSearchLogger(slog.New(slog.DiscardHandler)) })

	app.get(t, "/api/search?q=zzzznotfound")
	app.get(t, "/api/search?q=") // empty searches are not logged

	terms, err := searchlog.Rank(&buf)
	if err != nil {
		t.Fatal(err)
	}
	want := []searchlog.Term{{Query: "zzzznotfound", Language: "en", Searches: 1, Results: 0}}
	if !reflect.DeepEqual(terms, want) {
		t.Errorf("logged %+v, want %+v", terms, want)
	}
}
