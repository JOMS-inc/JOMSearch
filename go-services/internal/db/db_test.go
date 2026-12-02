package db_test

import (
	"testing"

	"github.com/JOMS-inc/JOMSearch/go-services/internal/db"
	"github.com/JOMS-inc/JOMSearch/go-services/internal/testdb"
)

// TestMigrateIsIdempotent: the app and the crawler both migrate on every
// start, so running Migrate on an up-to-date database must do nothing.
func TestMigrateIsIdempotent(t *testing.T) {
	conn := testdb.New(t) // already migrated once
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
}

// TestSearchColumnFollowsLanguage checks the generated search column: it is
// filled on INSERT and UPDATE without any trigger, and stems each page in
// its own language.
func TestSearchColumnFollowsLanguage(t *testing.T) {
	conn := testdb.New(t)

	matches := func(cfg, word string) int {
		t.Helper()
		var n int
		err := conn.QueryRow(
			`SELECT count(*) FROM pages WHERE search @@ to_tsquery($1::regconfig, $2)`, cfg, word,
		).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	// English stemming: "languages" and "language" share the stem "languag".
	if got := matches("english", "languages"); got != 2 {
		t.Errorf("english 'languages': %d pages, want 2", got)
	}
	// Danish stemming: "hovedstaden" (the capital) stems like "hovedstad".
	if got := matches("danish", "hovedstaden"); got != 1 {
		t.Errorf("danish 'hovedstaden': %d pages, want 1", got)
	}

	// UPDATE recomputes the column.
	if _, err := conn.Exec(`UPDATE pages SET content = 'Nothing here.' WHERE title = 'København'`); err != nil {
		t.Fatal(err)
	}
	if got := matches("danish", "hovedstad"); got != 0 {
		t.Errorf("after update: %d pages, want 0", got)
	}
}

func TestMigrationFlagsMD5Users(t *testing.T) {
	conn := testdb.New(t)

	// A legacy user with an MD5 hash who is not flagged, and a normal user.
	if _, err := conn.Exec(`
		INSERT INTO users (username, email, password, must_change_password) VALUES
		('legacy', 'legacy@example.com', '098f6bcd4621d373cade4e832627b4f6', FALSE),
		('modern', 'modern@example.com', '$2a$10$abcdefghijklmnopqrstuuJ4pTFIGfHFG1Yt1p0yG9g7.SE1sC9Pe', FALSE)`,
	); err != nil {
		t.Fatal(err)
	}

	// Pretend migration 2 has not run yet, then migrate.
	if _, err := conn.Exec(`DELETE FROM goose_db_version WHERE version_id = 2`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(conn); err != nil {
		t.Fatal(err)
	}

	for user, want := range map[string]bool{"legacy": true, "modern": false} {
		var got bool
		if err := conn.QueryRow(`SELECT must_change_password FROM users WHERE username = $1`, user).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: must_change_password = %v, want %v", user, got, want)
		}
	}
}
