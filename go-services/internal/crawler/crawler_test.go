package crawler

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/db"
	"github.com/JOMS-inc/JOMSearch/go-services/internal/searchlog"
	"github.com/JOMS-inc/JOMSearch/go-services/internal/testdb"
)

// fakeWikipedia answers like the real API. Pages come back out of order,
// as the real API does, to check that the crawler sorts by index.
const fakeResponse = `{"batchcomplete":true,"query":{"pages":[
	{"pageid":2,"title":"Kubernetes Operator","index":2,"fullurl":"https://en.wikipedia.org/wiki/Kubernetes_Operator","extract":"An operator extends Kubernetes."},
	{"pageid":1,"title":"Kubernetes","index":1,"fullurl":"https://en.wikipedia.org/wiki/Kubernetes","extract":"Kubernetes is a container orchestration system."},
	{"pageid":3,"title":"Empty","index":3,"fullurl":"https://en.wikipedia.org/wiki/Empty","extract":"  "}
]}}`

func newCrawler(t *testing.T, handler http.HandlerFunc) (*Crawler, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)

	conn := testdb.New(t)
	if err := db.Migrate(conn); err != nil {
		t.Fatal(err)
	}
	return &Crawler{
		DB:           conn,
		HTTP:         srv.Client(),
		APIURL:       func(string) string { return srv.URL },
		UserAgent:    "test",
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		PagesPerTerm: 5,
		Refresh:      time.Hour,
	}, &calls
}

func TestRunStoresSearchablePages(t *testing.T) {
	c, calls := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("gsrsearch"); got != "kubernetes" {
			t.Errorf("searched for %q", got)
		}
		if r.Header.Get("User-Agent") != "test" {
			t.Error("User-Agent not sent")
		}
		_, _ = io.WriteString(w, fakeResponse)
	})

	terms := []searchlog.Term{{Query: "kubernetes", Language: "en", Searches: 3}}
	st, err := c.Run(context.Background(), terms, 10)
	if err != nil {
		t.Fatal(err)
	}
	if st.Terms != 1 || st.Pages != 2 {
		t.Errorf("stats = %+v, want 1 term, 2 pages (the empty extract is skipped)", st)
	}

	// The new pages are in the full-text index, so search finds them.
	var n int
	if err := c.DB.QueryRow(`SELECT count(*) FROM pages WHERE search @@ to_tsquery('english', 'kubernetes')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("FTS finds %d kubernetes pages, want 2", n)
	}

	// Running again skips the term: it was crawled less than Refresh ago.
	st, err = c.Run(context.Background(), terms, 10)
	if err != nil {
		t.Fatal(err)
	}
	if st.Skipped != 1 || calls.Load() != 1 {
		t.Errorf("second run: stats = %+v, requests = %d; want skipped, no new request", st, calls.Load())
	}
}

func TestRunSkipsInvalidTerms(t *testing.T) {
	c, calls := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, fakeResponse)
	})
	terms := []searchlog.Term{
		{Query: "kubernetes", Language: "evil.example"}, // would end up in the hostname
		{Query: "x", Language: "en"},                    // too short
	}
	st, err := c.Run(context.Background(), terms, 10)
	if err != nil {
		t.Fatal(err)
	}
	if st.Skipped != 2 || calls.Load() != 0 {
		t.Errorf("stats = %+v, requests = %d; want both skipped, no requests", st, calls.Load())
	}
}

func TestRunRetriesFailedTermsNextTime(t *testing.T) {
	fail := true
	c, _ := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, fakeResponse)
	})
	terms := []searchlog.Term{{Query: "kubernetes", Language: "en"}}

	st, err := c.Run(context.Background(), terms, 10)
	if err != nil {
		t.Fatal(err)
	}
	if st.Failed != 1 {
		t.Fatalf("stats = %+v, want 1 failed", st)
	}

	fail = false
	st, err = c.Run(context.Background(), terms, 10)
	if err != nil {
		t.Fatal(err)
	}
	if st.Terms != 1 || st.Pages != 2 {
		t.Errorf("retry: stats = %+v, want the term crawled", st)
	}
}

func TestRunStopsAtMaxTerms(t *testing.T) {
	c, calls := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"query":{"pages":[]}}`)
	})
	terms := []searchlog.Term{
		{Query: "aa", Language: "en"}, {Query: "bb", Language: "en"}, {Query: "cc", Language: "en"},
	}
	if _, err := c.Run(context.Background(), terms, 2); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("made %d requests, want 2", calls.Load())
	}
}

// terms turns queries into English search terms.
func terms(queries ...string) []searchlog.Term {
	var ts []searchlog.Term
	for _, q := range queries {
		ts = append(ts, searchlog.Term{Query: q, Language: "en"})
	}
	return ts
}

// The log keeps every search forever. Terms crawled long ago must not push
// aside terms that were never crawled, or the crawler repeats the same ones.
func TestRunCrawlsNewTermsBeforeOldOnes(t *testing.T) {
	var asked []string
	c, _ := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("gsrsearch"))
		_, _ = io.WriteString(w, `{"query":{"pages":[]}}`)
	})
	for query, age := range map[string]time.Duration{"old": 2 * time.Hour, "recent": time.Minute} {
		if _, err := c.DB.Exec(
			`INSERT INTO crawled_terms (query, language, crawled_at, pages_added) VALUES ($1, 'en', $2, 0)`,
			query, time.Now().Add(-age),
		); err != nil {
			t.Fatal(err)
		}
	}
	// Crawled in English, so the Danish term still counts as new.
	all := append(terms("old", "recent", "new one", "new two"), searchlog.Term{Query: "recent", Language: "da"})

	st, err := c.Run(context.Background(), all, 4)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"new one", "new two", "recent", "old"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("crawled %q, want %q", asked, want)
	}
	if st.Terms != 4 || st.Skipped != 1 {
		t.Errorf("stats = %+v, want 4 terms and 1 skipped", st)
	}
}

func TestRunWaitsWhenAskedToSlowDown(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var refusedAt time.Time
			c, calls := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
				if refusedAt.IsZero() {
					refusedAt = time.Now()
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(status)
					return
				}
				if waited := time.Since(refusedAt); waited < time.Second {
					t.Errorf("tried again after %v, want at least 1s", waited)
				}
				_, _ = io.WriteString(w, fakeResponse)
			})
			st, err := c.Run(context.Background(), terms("kubernetes"), 10)
			if err != nil {
				t.Fatal(err)
			}
			if st.Terms != 1 || st.Failed != 0 || st.Pages != 2 || calls.Load() != 2 {
				t.Errorf("stats = %+v after %d requests, want the term crawled on the 2nd", st, calls.Load())
			}
		})
	}
}

func TestRunStopsWhenStillRateLimited(t *testing.T) {
	tests := []struct {
		name, retryAfter string
		wantCalls        int32
	}{
		{"refused every time", "0", maxAttempts},
		{"wait too long", "3600", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, calls := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", tt.retryAfter)
				w.WriteHeader(http.StatusTooManyRequests)
			})
			st, err := c.Run(context.Background(), terms("aa", "bb", "cc"), 10)
			if err != nil {
				t.Fatal(err)
			}
			if st.Failed != 1 || st.Terms != 0 || calls.Load() != tt.wantCalls {
				t.Errorf("stats = %+v after %d requests, want 1 failed after %d", st, calls.Load(), tt.wantCalls)
			}
			// Nothing is marked as crawled, so the next run starts with these terms.
			var n int
			if err := c.DB.QueryRow(`SELECT count(*) FROM crawled_terms`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("%d terms marked as crawled, want 0", n)
			}
		})
	}
}

// A short Retry-After must not use up all attempts within a second.
func TestRunBacksOffLongerEachTime(t *testing.T) {
	var at []time.Time
	c, _ := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		at = append(at, time.Now())
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	c.Backoff = 100 * time.Millisecond
	if _, err := c.Run(context.Background(), terms("aa"), 1); err != nil {
		t.Fatal(err)
	}
	if len(at) != 3 {
		t.Fatalf("%d requests, want 3", len(at))
	}
	if first, second := at[1].Sub(at[0]), at[2].Sub(at[1]); first < c.Backoff || second < 2*c.Backoff {
		t.Errorf("waited %v, then %v; want at least %v, then %v", first, second, c.Backoff, 2*c.Backoff)
	}
}

func TestRunNegativeMaxTermsCrawlsNothing(t *testing.T) {
	c, calls := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, fakeResponse)
	})
	if _, err := c.Run(context.Background(), terms("aa"), -1); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Errorf("made %d requests, want 0", calls.Load())
	}
}

// docker stop must end the run at once, also while it waits for Wikipedia.
func TestRunStopsWaitingWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c, _ := newCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		time.AfterFunc(100*time.Millisecond, cancel)
	})
	start := time.Now()
	if _, err := c.Run(ctx, terms("kubernetes"), 1); err != context.Canceled {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("stopped after %v", took)
	}
}

func TestRetryAfter(t *testing.T) {
	tests := []struct {
		value    string
		min, max time.Duration
		ok       bool
	}{
		{"46", 46 * time.Second, 46 * time.Second, true},
		{"0", 0, 0, true},
		{time.Now().Add(time.Minute).UTC().Format(http.TimeFormat), 50 * time.Second, time.Minute, true},
		{time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat), 0, 0, true},
		{"", 0, 0, false},
		{"-5", 0, 0, false},
		{strings.Repeat("9", 30), 0, 0, false},
	}
	for _, tt := range tests {
		got, ok := retryAfter(http.Header{"Retry-After": {tt.value}})
		if ok != tt.ok || got < tt.min || got > tt.max {
			t.Errorf("retryAfter(%q) = %v, %v; want %v to %v, %v", tt.value, got, ok, tt.min, tt.max, tt.ok)
		}
	}
}
