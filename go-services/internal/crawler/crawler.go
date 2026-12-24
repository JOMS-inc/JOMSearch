// Package crawler fills the pages table with Wikipedia articles for the
// things users search for (see package searchlog).
//
// It uses Wikipedia's API instead of scraping HTML: one request per search
// term returns the best matching articles with their intro as plain text.
// That is far less load on Wikipedia than downloading whole pages, it is what
// their bot policy asks for, and it does not break when the page layout
// changes. New pages are searchable at once: Postgres fills the generated
// pages.search column and its GIN index on every INSERT.
package crawler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/searchlog"
)

// Languages the crawler accepts. The language ends up in the API hostname
// (en.wikipedia.org), so only known values may get there; a search for
// language=evil.example must not make us send requests to another host.
// These are also the only values the pages table allows.
var Languages = map[string]bool{"en": true, "da": true}

// WikipediaAPI returns the API endpoint for a Wikipedia language edition.
func WikipediaAPI(lang string) string {
	return "https://" + lang + ".wikipedia.org/w/api.php"
}

// Crawler fetches articles for search terms and stores them.
type Crawler struct {
	DB        *sql.DB
	HTTP      *http.Client
	APIURL    func(lang string) string // WikipediaAPI, or a test server
	UserAgent string
	Log       *slog.Logger

	PagesPerTerm int           // articles to fetch per search term
	Delay        time.Duration // pause between requests (rate limit)
	Refresh      time.Duration // crawl a term again once it is this old
	Backoff      time.Duration // shortest wait when asked to slow down; doubles per attempt
}

// Stats summarises one run.
type Stats struct {
	Terms   int // terms fetched
	Skipped int // terms crawled less than Refresh ago, or not valid
	Failed  int // terms whose request failed (retried next run)
	Pages   int // new pages stored
}

// maxAttempts is how often one term is tried when Wikipedia asks us to slow
// down, and maxWait the longest pause we accept before trying again.
const (
	maxAttempts = 3
	maxWait     = 2 * time.Minute
)

// errRateLimited means Wikipedia still refuses requests after waiting.
var errRateLimited = errors.New("rate limited by Wikipedia")

// Run crawls up to maxTerms of terms. Terms that were never crawled come
// first, then those older than Refresh, each group in the given order.
//
// A failing term is logged and skipped so one bad request does not stop the
// run; it is not marked as crawled, so the next run tries it again. The run
// ends early if the context is cancelled (Ctrl+C, docker stop), or if
// Wikipedia keeps refusing us: every further request would fail as well.
func (c *Crawler) Run(ctx context.Context, terms []searchlog.Term, maxTerms int) (Stats, error) {
	due, skipped, err := c.due(terms)
	st := Stats{Skipped: skipped}
	if err != nil {
		return st, err
	}
	due = due[:min(len(due), max(maxTerms, 0))]
	for i, t := range due {
		if i > 0 {
			if err := sleep(ctx, c.Delay); err != nil {
				return st, err
			}
		}

		articles, err := c.fetchPolitely(ctx, t)
		if err != nil {
			if ctx.Err() != nil {
				return st, ctx.Err()
			}
			st.Failed++
			c.Log.Warn("fetch failed", "query", t.Query, "language", t.Language, "err", err)
			if errors.Is(err, errRateLimited) {
				c.Log.Warn("stopping early, the rest is left for the next run", "not_tried", len(due)-i-1)
				return st, nil
			}
			continue
		}
		added, err := c.store(t, articles)
		if err != nil {
			return st, err
		}
		st.Terms++
		st.Pages += added
		c.Log.Info("crawled", "query", t.Query, "language", t.Language,
			"searches", t.Searches, "found", len(articles), "new", added)
	}
	return st, nil
}

// due returns the terms to crawl and how many were skipped. New terms go
// before old ones: the log keeps every search forever, so otherwise the top
// terms would take up every run again as soon as they were older than Refresh.
func (c *Crawler) due(terms []searchlog.Term) (due []searchlog.Term, skipped int, err error) {
	crawledAt, err := c.crawledAt()
	if err != nil {
		return nil, 0, err
	}
	var old []searchlog.Term
	for _, t := range terms {
		at, crawled := crawledAt[[2]string{t.Query, t.Language}]
		switch {
		case !validTerm(t) || crawled && time.Since(at) < c.Refresh:
			skipped++
		case crawled:
			old = append(old, t)
		default:
			due = append(due, t)
		}
	}
	return append(due, old...), skipped, nil
}

func validTerm(t searchlog.Term) bool {
	n := len([]rune(t.Query))
	return Languages[t.Language] && n >= 2 && n <= 100
}

// crawledAt returns when each term, keyed by query and language, was crawled.
func (c *Crawler) crawledAt() (map[[2]string]time.Time, error) {
	rows, err := c.DB.Query(`SELECT query, language, crawled_at FROM crawled_terms`)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err reports read errors
	crawledAt := map[[2]string]time.Time{}
	for rows.Next() {
		var key [2]string
		var at time.Time
		if err := rows.Scan(&key[0], &key[1], &at); err != nil {
			return nil, err
		}
		crawledAt[key] = at
	}
	return crawledAt, rows.Err()
}

// Article is one Wikipedia page as returned by the API.
type Article struct {
	Title   string `json:"title"`
	URL     string `json:"fullurl"`
	Extract string `json:"extract"`
	Index   int    `json:"index"` // position in the search results
}

type apiResponse struct {
	Query struct {
		Pages []Article `json:"pages"`
	} `json:"query"`
	Error *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
}

// slowDownError is a response that asks us to wait before the next request.
type slowDownError struct {
	status string
	wait   time.Duration
}

func (e *slowDownError) Error() string { return "status " + e.status }

// fetchPolitely is fetch, but when Wikipedia asks us to slow down it waits as
// long as asked, but at least Backoff, and tries again. It returns
// errRateLimited if that doesn't help.
func (c *Crawler) fetchPolitely(ctx context.Context, t searchlog.Term) ([]Article, error) {
	for attempt := 1; ; attempt++ {
		articles, err := c.fetch(ctx, t)
		var slow *slowDownError
		if !errors.As(err, &slow) {
			return articles, err
		}
		if attempt == maxAttempts || slow.wait > maxWait {
			return nil, fmt.Errorf("%w: %w", errRateLimited, err)
		}
		// A very short Retry-After must not use up all attempts at once.
		wait := max(slow.wait, c.Backoff<<(attempt-1))
		c.Log.Info("asked to slow down", "status", slow.status, "wait", wait)
		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// retryAfter reads the Retry-After header, which holds seconds or a date.
func retryAfter(h http.Header) (time.Duration, bool) {
	v := h.Get("Retry-After")
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second, true
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(time.Until(at), 0), true
	}
	return 0, false
}

// fetch searches Wikipedia for t and returns the matching articles with
// their intro text, best match first.
func (c *Crawler) fetch(ctx context.Context, t searchlog.Term) ([]Article, error) {
	params := url.Values{
		"action":        {"query"},
		"format":        {"json"},
		"formatversion": {"2"},
		// generator=search runs a search and feeds the hits to prop=...,
		// so search + content is a single request.
		"generator":    {"search"},
		"gsrsearch":    {t.Query},
		"gsrlimit":     {fmt.Sprint(c.PagesPerTerm)},
		"gsrnamespace": {"0"}, // articles only, no talk/user pages
		"prop":         {"extracts|info"},
		"exintro":      {"1"}, // the intro; full text is limited to 1 page per request
		"explaintext":  {"1"}, // plain text instead of HTML
		"exlimit":      {"max"},
		"inprop":       {"url"},
		"redirects":    {"1"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.APIURL(t.Language)+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	wait, asked := retryAfter(resp.Header)
	if resp.StatusCode == http.StatusTooManyRequests && !asked {
		wait = time.Minute // the limits are per minute
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable && asked {
		return nil, &slowDownError{status: resp.Status, wait: wait}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %s", resp.Status)
	}

	var body apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if body.Error != nil {
		return nil, fmt.Errorf("api error %s: %s", body.Error.Code, body.Error.Info)
	}

	var articles []Article
	for _, a := range body.Query.Pages {
		a.Extract = strings.TrimSpace(a.Extract)
		if a.Title != "" && a.URL != "" && a.Extract != "" {
			articles = append(articles, a)
		}
	}
	// The API returns pages in no particular order; index is the search rank.
	sort.Slice(articles, func(i, j int) bool { return articles[i].Index < articles[j].Index })
	return articles, nil
}

// store inserts the articles and marks t as crawled, in one transaction.
// Pages that already exist (same title or URL) are left alone.
// It returns how many pages were new.
func (c *Crawler) store(t searchlog.Term, articles []Article) (int, error) {
	tx, err := c.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	now := time.Now().UTC()
	added := 0
	for _, a := range articles {
		res, err := tx.Exec(
			`INSERT INTO pages (title, url, language, last_updated, content)
			 VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
			a.Title, a.URL, t.Language, now, a.Extract,
		)
		if err != nil {
			return 0, fmt.Errorf("insert %q: %w", a.Title, err)
		}
		n, _ := res.RowsAffected()
		added += int(n)
	}

	if _, err := tx.Exec(
		`INSERT INTO crawled_terms (query, language, crawled_at, pages_added) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (query, language) DO UPDATE SET crawled_at = excluded.crawled_at, pages_added = excluded.pages_added`,
		t.Query, t.Language, now, added,
	); err != nil {
		return 0, err
	}
	return added, tx.Commit()
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
