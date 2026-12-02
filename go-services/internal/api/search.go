package api

import (
	"database/sql"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/metrics"
	"github.com/JOMS-inc/JOMSearch/go-services/internal/searchlog"
)

// searchLogger records every search. It discards by default (tests), and
// main sets a real one with SetSearchLogger.
var searchLogger = slog.New(slog.DiscardHandler)

// SetSearchLogger sets where searches are logged.
func SetSearchLogger(l *slog.Logger) { searchLogger = l }

// SearchResponse is the body of GET /api/search. The course API spec calls
// the result list "data".
type SearchResponse struct {
	Data []SearchResult `json:"data"`
}

// SearchHandler handles GET /api/search and returns the results as JSON.
//
// @Summary     Search
// @Description Full-text search over the pages table. Every search is logged for the crawler.
// @Tags        api
// @Produce     json
// @Param       q        query string true  "Search query"
// @Param       language query string false "Language" Enums(en, da) default(en)
// @Success     200 {object} SearchResponse
// @Failure     422 {object} AuthResponse "q is missing or empty"
// @Failure     500 {object} AuthResponse
// @Router      /api/search [get]
func SearchHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		if strings.TrimSpace(q) == "" {
			writeAuthJSON(w, http.StatusUnprocessableEntity, "Query parameter q is required.")
			return
		}
		language := r.URL.Query().Get("language")
		if language == "" {
			language = "en"
		}

		results, err := searchPages(db, q, language, "api")
		if err != nil {
			writeAuthJSON(w, http.StatusInternalServerError, "database error")
			return
		}
		if results == nil {
			results = []SearchResult{} // "data": [] rather than null
		}
		writeJSON(w, http.StatusOK, SearchResponse{Data: results})
	}
}

// RegisterSearchRoutes wirer /api/search op.
func RegisterSearchRoutes(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("GET /api/search", SearchHandler(db))
}

// searchPages finds pages in the given language that match q, best first.
// source ("html" or "api") is only used to label the search metrics.
//
// It uses the GIN index on pages.search (see db/migrations) instead of
// `content LIKE '%q%'`. A LIKE with a leading % cannot use an index, so the
// database has to read every page. The GIN index maps each word to the
// pages containing it, so only matching pages are read, and ts_rank orders
// them by relevance (title matches weigh more than content matches).
func searchPages(db *sql.DB, q, language, source string) ([]SearchResult, error) {
	match := tsQuery(q)
	if match == "" {
		return nil, nil
	}

	start := time.Now()
	// The query is stemmed with the same language config as the pages
	// (danish or english), so "programming" and "programs" both find "program".
	rows, err := db.Query(`
		SELECT url, title, substr(content, 1, 200) AS description
		FROM pages,
		     to_tsquery(CASE $2 WHEN 'da' THEN 'danish'::regconfig ELSE 'english'::regconfig END, $1) AS q
		WHERE language = $2 AND search @@ q
		ORDER BY ts_rank(search, q) DESC, title`,
		match, language,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []SearchResult
	for rows.Next() {
		var res SearchResult
		if err := rows.Scan(&res.URL, &res.Title, &res.Description); err != nil {
			return nil, err
		}
		results = append(results, res)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Log after the query so the line includes how many results it found.
	// Searches with 0 results show what content is missing.
	searchlog.Log(searchLogger, q, language, len(results))
	metrics.SearchDuration.WithLabelValues(language).Observe(time.Since(start).Seconds())
	metrics.SearchResults.Observe(float64(len(results)))
	metrics.Searches.WithLabelValues(language, source, metrics.Outcome(len(results))).Inc()
	return results, nil
}

// maxQueryWords caps how many words of a search are used.
const maxQueryWords = 10

// tsQuery turns user input into a safe to_tsquery string.
//
// to_tsquery has its own syntax (& | ! <-> : * parentheses), so raw input
// like `foo(` would be a syntax error. Keeping only runs of letters and
// digits removes all of it. Each word gets :* (prefix match), so "prog"
// still finds "programming", and words are joined with & (all must match).
// Example: `Go (prog` -> `go:* & prog:*`.
func tsQuery(q string) string {
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(words) > maxQueryWords {
		words = words[:maxQueryWords]
	}
	for i, w := range words {
		words[i] = w + ":*"
	}
	return strings.Join(words, " & ")
}
