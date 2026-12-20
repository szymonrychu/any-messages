package migrations_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/szymonrychu/any-messages/internal/migrations"
	_ "modernc.org/sqlite"
)

func openSQLite(t *testing.T) *sql.DB {
	t.Helper()
	dsn := migrations.SQLiteDSN(filepath.Join(t.TempDir(), "a.db"),
		"_pragma=busy_timeout(5000)", "_pragma=foreign_keys(1)")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// openPostgres returns a database from ANY_MESSAGES_TEST_POSTGRES_URL, emptied first.
// CI provides it; without it the Postgres run is skipped.
func openPostgres(t *testing.T) *sql.DB {
	t.Helper()
	url := os.Getenv("ANY_MESSAGES_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("ANY_MESSAGES_TEST_POSTGRES_URL not set; Postgres migrations are proven in CI")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	return db
}

// eachDriver runs fn as a subtest against a fresh empty database per driver.
func eachDriver(t *testing.T, fn func(t *testing.T, db *sql.DB, driver migrations.Driver)) {
	t.Helper()
	opens := []struct {
		driver migrations.Driver
		open   func(*testing.T) *sql.DB
	}{{migrations.SQLite, openSQLite}, {migrations.Postgres, openPostgres}}
	for _, o := range opens {
		t.Run(string(o.driver), func(t *testing.T) { fn(t, o.open(t), o.driver) })
	}
}

// userTables lists the tables the migrations created, goose's own and SQLite's
// internal ones left out.
func userTables(t *testing.T, db *sql.DB, driver migrations.Driver) []string {
	t.Helper()
	q := "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT IN ('sqlite_sequence', 'goose_db_version') ORDER BY name"
	if driver == migrations.Postgres {
		q = "SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_name <> 'goose_db_version' ORDER BY table_name"
	}
	rows, err := db.Query(q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRunCreatesTheSchema(t *testing.T) {
	eachDriver(t, func(t *testing.T, db *sql.DB, driver migrations.Driver) {
		got, err := migrations.Run(context.Background(), db, driver)
		if err != nil {
			t.Fatal(err)
		}
		want, err := migrations.Latest(driver)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("version = %d, want latest %d", got, want)
		}
		tables := []string{"channels", "deliveries", "events", "members", "messages", "rag_cursor", "read_cursors", "tenant_counters"}
		if got := userTables(t, db, driver); !slices.Equal(got, tables) {
			t.Errorf("tables = %v, want %v", got, tables)
		}
	})
}

func TestRunIsIdempotent(t *testing.T) {
	eachDriver(t, func(t *testing.T, db *sql.DB, driver migrations.Driver) {
		first, err := migrations.Run(context.Background(), db, driver)
		if err != nil {
			t.Fatal(err)
		}
		again, err := migrations.Run(context.Background(), db, driver)
		if err != nil {
			t.Fatal(err)
		}
		if first != again {
			t.Errorf("versions differ: %d vs %d", first, again)
		}
		var applied int
		if err := db.QueryRow("SELECT count(*) FROM goose_db_version WHERE version_id > 0").Scan(&applied); err != nil || int64(applied) != first {
			t.Errorf("applied migrations after the second run = %d (%v), want %d", applied, err, first)
		}
	})
}

func TestConcurrentSQLiteStartsMigrateOnce(t *testing.T) {
	// Two handles stand in for two processes; neither DSN sets busy_timeout, so
	// waiting for the other migrator must come from Run itself.
	path := filepath.Join(t.TempDir(), "shared.db")
	const n = 4
	dbs := make([]*sql.DB, n)
	for i := range dbs {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		dbs[i] = db
	}
	want, err := migrations.Latest(migrations.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, db := range dbs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := migrations.Run(context.Background(), db, migrations.SQLite)
			if err != nil || v != want {
				t.Errorf("Run = %d, %v; want %d", v, err, want)
			}
		}()
	}
	wg.Wait()
	var applied int
	if err := dbs[0].QueryRow("SELECT count(*) FROM goose_db_version WHERE version_id > 0").Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != int(want) {
		t.Errorf("applied migrations = %d, want %d", applied, want)
	}
}

func TestRunRejectsUnknownDriver(t *testing.T) {
	if _, err := migrations.Run(context.Background(), openSQLite(t), migrations.Driver("mysql")); err == nil {
		t.Fatal("want error")
	}
}
