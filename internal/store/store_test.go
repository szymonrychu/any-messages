package store_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/store"
	"github.com/szymonrychu/any-messages/internal/store/storetest"
)

func openSQLite(t *testing.T) *store.Store {
	return open(t, config.Database{Driver: "sqlite", URL: "file:" + filepath.Join(t.TempDir(), "a.db")})
}

// openPostgres is an emptied database from ANY_MESSAGES_TEST_POSTGRES_URL, or a skip.
func openPostgres(t *testing.T) *store.Store {
	t.Helper()
	url := os.Getenv("ANY_MESSAGES_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("ANY_MESSAGES_TEST_POSTGRES_URL not set; the Postgres suite runs in CI")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	return open(t, config.Database{Driver: "postgres", URL: url})
}

func TestStoreSQLite(t *testing.T)   { storetest.Run(t, openSQLite) }
func TestStorePostgres(t *testing.T) { storetest.Run(t, openPostgres) }

func open(t *testing.T, d config.Database) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestOpenRefusesInMemory(t *testing.T) {
	if _, err := store.Open(t.Context(), config.Database{Driver: "sqlite", URL: "file::memory:"}); err == nil {
		t.Fatal("in-memory sqlite opened")
	}
}

func TestOpenSQLiteUnescapesPathOnce(t *testing.T) {
	dir := t.TempDir()
	open(t, config.Database{Driver: "sqlite", URL: "file:" + dir + "/a%20b.db"})
	if _, err := os.Stat(filepath.Join(dir, "a b.db")); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSQLiteKeepsURLParams(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	open(t, config.Database{Driver: "sqlite", URL: "file:" + path + "?_pragma=application_id(4242)"})
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var id int
	if err := db.QueryRowContext(t.Context(), "PRAGMA application_id").Scan(&id); err != nil || id != 4242 {
		t.Fatalf("application_id = %d (%v), want 4242", id, err)
	}
}

func TestOpenSQLiteFromDataDirWithURLCharacters(t *testing.T) {
	cfg := config.Default()
	name := "100% sure#x"
	if runtime.GOOS != "windows" {
		name = "100% sure?#x" // ? is an illegal filename character on Windows
	}
	cfg.DataDir = filepath.Join(t.TempDir(), name)
	open(t, cfg.DatabaseFor("acme"))
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "tenants", "acme.db")); err != nil {
		t.Fatal(err)
	}
}

// TestBackupCoversEverySchemaColumn fails when a migration adds a column the
// backup does not carry.
func TestBackupCoversEverySchemaColumn(t *testing.T) {
	want := map[string]bool{}
	for _, tb := range store.BackupTables {
		for _, c := range tb.Columns {
			want[tb.Name+"."+c.Name] = true
		}
	}
	check := func(t *testing.T, db *sql.DB, q string) {
		t.Helper()
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		got := map[string]bool{}
		for rows.Next() {
			var col string
			if err := rows.Scan(&col); err != nil {
				t.Fatal(err)
			}
			got[col] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		for c := range got {
			if !want[c] {
				t.Errorf("schema column %s is not backed up", c)
			}
		}
		for c := range want {
			if !got[c] {
				t.Errorf("backed-up column %s is not in the schema", c)
			}
		}
	}
	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "a.db")
		open(t, config.Database{Driver: "sqlite", URL: "file:" + path})
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		check(t, db, `SELECT m.name || '.' || p.name FROM sqlite_master m, pragma_table_info(m.name) p
			WHERE m.type = 'table' AND m.name NOT IN ('sqlite_sequence', 'goose_db_version')`)
	})
	t.Run("postgres", func(t *testing.T) {
		url := os.Getenv("ANY_MESSAGES_TEST_POSTGRES_URL")
		if url == "" {
			t.Skip("ANY_MESSAGES_TEST_POSTGRES_URL not set; the Postgres suite runs in CI")
		}
		db, err := sql.Open("pgx", url)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		if _, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
			t.Fatal(err)
		}
		open(t, config.Database{Driver: "postgres", URL: url})
		check(t, db, `SELECT table_name || '.' || column_name FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name NOT IN ('goose_db_version')`)
	})
}
