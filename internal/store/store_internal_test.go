package store

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// The store has no domain tables yet, so these tests build two scratch tables
// of their own and point BackupTables at them. They run on SQLite always and on
// Postgres when ANY_MESSAGES_TEST_POSTGRES_URL is set (CI).

var scratchTables = []BackupTable{
	{Name: "things", OrderBy: "id", Identity: "id", Columns: join(cols(Int, "id"), cols(Text, "tenant_id", "name"), cols(Time, "created_at"), cols(NullTime, "seen_at"))},
	{Name: "parts", OrderBy: "thing_id, n", Columns: join(cols(Int, "thing_id", "n"), cols(Text, "label"))},
}

const (
	scratchSQLite = `CREATE TABLE things (
		id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL, name TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT ({now}), seen_at TEXT, UNIQUE (tenant_id, name));
		CREATE TABLE parts (thing_id INTEGER NOT NULL REFERENCES things (id), n INTEGER NOT NULL, label TEXT NOT NULL, PRIMARY KEY (thing_id, n))`
	scratchPostgres = `CREATE TABLE things (
		id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, tenant_id TEXT NOT NULL, name TEXT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT {now}, seen_at TIMESTAMPTZ, UNIQUE (tenant_id, name));
		CREATE TABLE parts (thing_id BIGINT NOT NULL REFERENCES things (id), n INTEGER NOT NULL, label TEXT NOT NULL, PRIMARY KEY (thing_id, n))`
)

func openStore(t *testing.T, d config.Database) *Store {
	t.Helper()
	s, err := Open(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func sqliteStore(t *testing.T) *Store {
	return openStore(t, config.Database{Driver: "sqlite", URL: "file:" + filepath.Join(t.TempDir(), "a.db")})
}

// postgresStore is an emptied database from ANY_MESSAGES_TEST_POSTGRES_URL, or a skip.
func postgresStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("ANY_MESSAGES_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("ANY_MESSAGES_TEST_POSTGRES_URL not set; the Postgres run is in CI")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	return openStore(t, config.Database{Driver: "postgres", URL: url})
}

// withScratch creates the scratch tables in s and backs up only those until the test ends.
func withScratch(t *testing.T, s *Store) {
	t.Helper()
	old := BackupTables
	BackupTables = scratchTables
	t.Cleanup(func() { BackupTables = old })
	ddl := scratchSQLite
	if s.pg {
		ddl = scratchPostgres
	}
	if err := s.Tx(t.Context(), func(tx *Tx) error {
		for _, stmt := range splitStatements(ddl) {
			if _, err := tx.exec(t.Context(), stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func splitStatements(ddl string) []string {
	var out []string
	start := 0
	depth := 0
	for i, r := range ddl {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ';':
			if depth == 0 {
				out = append(out, ddl[start:i])
				start = i + 1
			}
		}
	}
	return append(out, ddl[start:])
}

// eachDialect runs fn on a fresh store per dialect, with the scratch tables.
func eachDialect(t *testing.T, fn func(t *testing.T, s *Store)) {
	t.Helper()
	for _, d := range []struct {
		name string
		open func(*testing.T) *Store
	}{{"sqlite", sqliteStore}, {"postgres", postgresStore}} {
		t.Run(d.name, func(t *testing.T) {
			s := d.open(t)
			withScratch(t, s)
			fn(t, s)
		})
	}
}

// fill writes rows in two tenants, with and without the nullable timestamp.
func fill(t *testing.T, s *Store) {
	t.Helper()
	ctx := t.Context()
	if err := s.Tx(ctx, func(tx *Tx) error {
		for _, r := range []struct{ tenant, name string }{{"a", "x"}, {"a", "y"}, {"b", "x"}} {
			if _, err := tx.exec(ctx, "INSERT INTO things (tenant_id, name) VALUES (?, ?)", r.tenant, r.name); err != nil {
				return err
			}
		}
		if _, err := tx.exec(ctx, "UPDATE things SET seen_at = {now} WHERE name = ? AND tenant_id = ?", "y", "a"); err != nil {
			return err
		}
		_, err := tx.exec(ctx, "INSERT INTO parts (thing_id, n, label) VALUES (?, ?, ?)", 1, 1, "bolt <b> & \"q\"")
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

type row struct {
	table string
	vals  map[string]any
}

func dump(t *testing.T, s *Store) []row {
	t.Helper()
	var out []row
	if err := s.ExportBackup(t.Context(), func(table string, r map[string]any) error {
		out = append(out, row{table, r})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func load(t *testing.T, s *Store, rows []row, replace bool) error {
	t.Helper()
	i := 0
	return s.ImportBackup(t.Context(), replace, func() (string, map[string]any, error) {
		if i == len(rows) {
			return "", nil, io.EOF
		}
		i++
		return rows[i-1].table, rows[i-1].vals, nil
	})
}

func equal(t *testing.T, got, want []row) {
	t.Helper()
	if !slices.EqualFunc(got, want, func(a, b row) bool {
		if a.table != b.table || len(a.vals) != len(b.vals) {
			return false
		}
		for k, v := range a.vals {
			if w, ok := b.vals[k]; !ok || w != v {
				return false
			}
		}
		return true
	}) {
		t.Fatalf("dumps differ:\n got  %v\n want %v", got, want)
	}
}

func TestBackupRoundTrip(t *testing.T) {
	eachDialect(t, func(t *testing.T, s *Store) {
		fill(t, s)
		want := dump(t, s)
		if len(want) != 4 || want[1].vals["seen_at"] == nil || want[0].vals["seen_at"] != nil {
			t.Fatalf("fill produced %v", want)
		}
		if err := load(t, s, want, true); err != nil {
			t.Fatal(err)
		}
		equal(t, dump(t, s), want)
		// The identity counter restarts after the imported ids.
		var id int64
		if err := s.Tx(t.Context(), func(tx *Tx) error {
			if _, err := tx.exec(t.Context(), "INSERT INTO things (tenant_id, name) VALUES (?, ?)", "a", "after"); err != nil {
				return err
			}
			return tx.row(t.Context(), "SELECT id FROM things WHERE name = ?", "after").Scan(&id)
		}); err != nil || id != 4 {
			t.Fatalf("new id %d (%v), want 4", id, err)
		}
	})
}

func TestBackupNeedsReplace(t *testing.T) {
	eachDialect(t, func(t *testing.T, s *Store) {
		fill(t, s)
		want := dump(t, s)
		if err := load(t, s, want[:1], false); !errors.Is(err, messages.ErrExists) {
			t.Fatalf("import into a non-empty store: %v", err)
		}
		equal(t, dump(t, s), want)
	})
}

func TestBackupRejectsBadRows(t *testing.T) {
	thing := map[string]any{"id": int64(1), "tenant_id": "a", "name": "x", "created_at": "2026-12-12T00:00:00.000000Z", "seen_at": nil}
	part := map[string]any{"thing_id": int64(1), "n": int64(1), "label": "l"}
	cases := map[string][]row{
		"unknown table":       {{"nope", map[string]any{}}},
		"missing column":      {{"parts", map[string]any{"thing_id": int64(1), "n": int64(1)}}},
		"wrong type":          {{"parts", map[string]any{"thing_id": "1", "n": int64(1), "label": "l"}}},
		"tables out of order": {{"things", thing}, {"parts", part}, {"things", thing}},
	}
	eachDialect(t, func(t *testing.T, s *Store) {
		for name, rows := range cases {
			if err := load(t, s, rows, false); !errors.Is(err, messages.ErrInvalid) {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if got := dump(t, s); len(got) != 0 {
			t.Fatalf("a refused import left rows: %v", got)
		}
	})
}

// TestBackupMovesBetweenDialects copies SQLite to Postgres and back: every row
// survives both hops unchanged (SQLite timestamps carry milliseconds, which
// Postgres keeps exactly).
func TestBackupMovesBetweenDialects(t *testing.T) {
	src := sqliteStore(t)
	withScratch(t, src)
	fill(t, src)
	want := dump(t, src)

	pg := postgresStore(t)
	withScratch(t, pg)
	if err := load(t, pg, want, false); err != nil {
		t.Fatal(err)
	}
	equal(t, dump(t, pg), want)

	dst := sqliteStore(t)
	withScratch(t, dst)
	if err := load(t, dst, dump(t, pg), false); err != nil {
		t.Fatal(err)
	}
	equal(t, dump(t, dst), want)
}

func TestBackupOfAnEmptySchemaIsEmpty(t *testing.T) {
	for name, open := range map[string]func(*testing.T) *Store{"sqlite": sqliteStore, "postgres": postgresStore} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			if got := dump(t, s); len(got) != 0 {
				t.Fatalf("dump of an empty schema: %v", got)
			}
			if err := load(t, s, nil, false); err != nil {
				t.Fatalf("empty import: %v", err)
			}
		})
	}
}

func TestTxRollsBackOnError(t *testing.T) {
	eachDialect(t, func(t *testing.T, s *Store) {
		boom := errors.New("boom")
		err := s.Tx(t.Context(), func(tx *Tx) error {
			if _, err := tx.exec(t.Context(), "INSERT INTO things (tenant_id, name) VALUES (?, ?)", "a", "x"); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
		if got := dump(t, s); len(got) != 0 {
			t.Fatalf("a failed transaction left rows: %v", got)
		}
	})
}

func TestReadTxRefusesWrites(t *testing.T) {
	eachDialect(t, func(t *testing.T, s *Store) {
		err := s.Read(t.Context(), func(tx *Tx) error {
			_, err := tx.exec(t.Context(), "INSERT INTO things (tenant_id, name) VALUES (?, ?)", "a", "x")
			return err
		})
		if err == nil {
			t.Fatal("a read transaction wrote")
		}
	})
}

func TestUniqueViolationIsRecognised(t *testing.T) {
	eachDialect(t, func(t *testing.T, s *Store) {
		fill(t, s)
		err := s.Tx(t.Context(), func(tx *Tx) error {
			_, err := tx.exec(t.Context(), "INSERT INTO things (tenant_id, name) VALUES (?, ?)", "a", "x")
			return err
		})
		if !isUnique(err) {
			t.Fatalf("duplicate name: isUnique(%v) = false", err)
		}
		if isUnique(errors.New("other")) {
			t.Fatal("isUnique accepted a foreign error")
		}
	})
}

func TestCollectScansEveryRowAndMapsNoRows(t *testing.T) {
	eachDialect(t, func(t *testing.T, s *Store) {
		fill(t, s)
		var names []string
		err := s.Read(t.Context(), func(tx *Tx) error {
			var err error
			names, err = collect(t.Context(), tx, func(r scanner) (string, error) {
				var n string
				return n, r.Scan(&n)
			}, "SELECT name FROM things WHERE tenant_id = ? ORDER BY name", "a")
			if err != nil {
				return err
			}
			var at time.Time
			if err := tx.row(t.Context(), "SELECT created_at FROM things WHERE id = ?", 1).Scan(ts{&at}); err != nil || time.Since(at) > time.Minute || at.Location() != time.UTC && at.Location().String() != "UTC" {
				t.Errorf("created_at = %v (%v), want a recent UTC time", at, err)
			}
			err = tx.row(t.Context(), "SELECT name FROM things WHERE id = ?", 99).Scan(new(string))
			if !errors.Is(notFound(err, messages.ErrNotFound), messages.ErrNotFound) {
				t.Errorf("notFound(%v) did not map to ErrNotFound", err)
			}
			return nil
		})
		if err != nil || !slices.Equal(names, []string{"x", "y"}) {
			t.Fatalf("names = %v (%v)", names, err)
		}
	})
}

func TestRewriteNumbersPlaceholders(t *testing.T) {
	q := "SELECT 1 WHERE a = ? AND b = ? AND c < {now}"
	if got := (&Tx{pg: true}).rewrite(q); got != "SELECT 1 WHERE a = $1 AND b = $2 AND c < now()" {
		t.Errorf("postgres: %s", got)
	}
	if got := (&Tx{}).rewrite(q); got != "SELECT 1 WHERE a = ? AND b = ? AND c < strftime('%Y-%m-%dT%H:%M:%fZ', 'now')" {
		t.Errorf("sqlite: %s", got)
	}
}

func TestPanicRollsBackAndNextWriteWorks(t *testing.T) {
	eachDialect(t, func(t *testing.T, s *Store) {
		insert := func(ctx context.Context, tx *Tx, name string) error {
			_, err := tx.exec(ctx, "INSERT INTO things (tenant_id, name) VALUES (?, ?)", "a", name)
			return err
		}
		func() {
			defer func() {
				if recover() == nil {
					t.Error("the panic was swallowed")
				}
			}()
			_ = s.Tx(t.Context(), func(tx *Tx) error {
				if err := insert(t.Context(), tx, "lost"); err != nil {
					t.Error(err)
				}
				panic("boom")
			})
		}()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := s.Tx(ctx, func(tx *Tx) error { return insert(ctx, tx, "kept") }); err != nil {
			t.Fatalf("the write after a panic: %v", err)
		}
		if rows := dump(t, s); len(rows) != 1 || rows[0].vals["name"] != "kept" {
			t.Errorf("rows %v: the panicking transaction was committed", rows)
		}
	})
}
