package db_test

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"fmt"
	"testing"

	"golang.org/x/crypto/bcrypt"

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

	// Later migrations must be pending too: goose refuses to run an older
	// one after a newer one.
	migrateAgainFrom(t, conn, 2)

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

// migrateAgainFrom makes goose forget version and everything after it, then
// migrates, so those migrations run on the rows the test has inserted.
func migrateAgainFrom(t *testing.T, conn *sql.DB, version int) {
	t.Helper()
	if _, err := conn.Exec(`DELETE FROM goose_db_version WHERE version_id >= $1`, version); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(conn); err != nil {
		t.Fatal(err)
	}
}

// TestMigrationLocksOnlyLeakedAccounts: only the 9 leaked accounts may be
// locked, and only while they are still flagged. Everyone else, including
// other flagged users, must be left exactly as they were.
func TestMigrationLocksOnlyLeakedAccounts(t *testing.T) {
	conn := testdb.New(t)
	// The seeded admin user has id 1, which this test needs.
	if _, err := conn.Exec(`DELETE FROM users`); err != nil {
		t.Fatal(err)
	}

	sum := md5.Sum([]byte("made-up password"))
	md5Hash := hex.EncodeToString(sum[:])
	b, err := bcrypt.GenerateFromPassword([]byte("made-up password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	bcryptHash := string(b)

	users := []struct {
		id         int
		password   string
		flagged    bool
		wantLocked bool
	}{
		// Leaked and still flagged, whatever the password looks like.
		{1, md5Hash, true, true},
		{3, md5Hash, true, true},
		{4, md5Hash, true, true},
		{5, md5Hash, true, true},
		{6, md5Hash, true, true},
		{7, md5Hash, true, true},
		{8, bcryptHash, true, true}, // logged in, which upgraded the hash, but never chose a new password
		{10, "plain", true, true},
		// Leaked, but has chosen a new password since.
		{9, bcryptHash, false, false},
		// Flagged after the breach, but not in the leaked file.
		{2, bcryptHash, true, false},
		{11, bcryptHash, true, false},
		{500, md5Hash, true, false},
		// Not flagged and not leaked.
		{501, bcryptHash, false, false},
	}
	for _, u := range users {
		if _, err := conn.Exec(
			`INSERT INTO users (id, username, email, password, must_change_password) VALUES ($1, $2, $3, $4, $5)`,
			u.id, fmt.Sprintf("user%d", u.id), fmt.Sprintf("user%d@example.com", u.id), u.password, u.flagged,
		); err != nil {
			t.Fatal(err)
		}
	}

	migrateAgainFrom(t, conn, 3)

	for _, u := range users {
		want := u.password
		if u.wantLocked {
			want = "!locked"
		}
		var username, email, password string
		var flagged bool
		if err := conn.QueryRow(
			`SELECT username, email, password, must_change_password FROM users WHERE id = $1`, u.id,
		).Scan(&username, &email, &password, &flagged); err != nil {
			t.Fatal(err)
		}
		if password != want || flagged != u.flagged {
			t.Errorf("id %d: password %q, flagged %v; want %q, %v", u.id, password, flagged, want, u.flagged)
		}
		if username != fmt.Sprintf("user%d", u.id) || email != username+"@example.com" {
			t.Errorf("id %d: username or email changed to %q, %q", u.id, username, email)
		}
	}
}
