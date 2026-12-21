package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// Kind is the portable type of a backed-up column. JSON columns are TEXT in
// both dialects, so they are Text here.
type Kind int

// Column kinds. In a row, Text is a string, Int a number, Bool a bool and Time
// a UTC string in BackupTimeLayout; Bytes is a base64 string; NullTime, NullText
// and NullInt are the same or nil. SQLite keeps a Bool as 0 or 1.
const (
	Text Kind = iota
	Int
	Time
	NullTime
	Bytes
	NullText
	Bool
	NullInt
)

// BackupTimeLayout is the portable timestamp: microseconds (Postgres
// precision); SQLite keeps milliseconds of it.
const BackupTimeLayout = "2006-01-02T15:04:05.000000Z"

// sqliteTime is the {now} format SQLite columns hold.
const sqliteTime = "2006-01-02T15:04:05.000Z"

// Column is one backed-up column.
type Column struct {
	Name string
	Kind Kind
}

// BackupTable is one table: its columns, the order rows are read in and the
// identity column Postgres must override on insert and restart after.
type BackupTable struct {
	Name     string
	OrderBy  string
	Identity string
	Columns  []Column
}

func cols(kind Kind, names ...string) []Column {
	out := make([]Column, len(names))
	for i, n := range names {
		out[i] = Column{n, kind}
	}
	return out
}

func join(parts ...[]Column) []Column {
	var out []Column
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// BackupTables are every table, in restore (foreign key) order. Goose's own
// version table is not part of a backup.
var BackupTables = []BackupTable{
	{Name: "tenant_counters", OrderBy: "tenant_id", Columns: join(cols(Text, "tenant_id"), cols(Int, "next_seq"))},
	{Name: "channels", OrderBy: "id", Identity: "id", Columns: join(cols(Int, "id"), cols(Text, "tenant_id", "name", "topic", "state", "kind", "created_by", "creator_id"),
		cols(Time, "created_at"), cols(NullTime, "archived_at"), cols(Bool, "members_only"))},
	{Name: "messages", OrderBy: "id", Identity: "id", Columns: join(cols(Int, "id"), cols(Text, "tenant_id"), cols(Int, "channel_id", "seq"),
		cols(Text, "sender_kind", "sender_id", "sender_name"), cols(Bool, "sender_admin"), cols(Text, "body"), cols(NullInt, "reply_to"),
		cols(Text, "mentions", "idem_key"), cols(Int, "hop"), cols(Time, "created_at"))},
	{Name: "events", OrderBy: "tenant_id, seq", Columns: join(cols(Text, "tenant_id"), cols(Int, "seq"), cols(Text, "kind"), cols(Int, "channel_id"),
		cols(Text, "channel_name"), cols(NullInt, "message_id"), cols(Text, "actor"), cols(Time, "at"))},
	{Name: "rag_cursor", OrderBy: "tenant_id", Columns: join(cols(Text, "tenant_id"), cols(Int, "seq"), cols(Time, "updated_at"))},
	{Name: "members", OrderBy: "tenant_id, channel_id, member_id", Columns: join(cols(Text, "tenant_id"), cols(Int, "channel_id"),
		cols(Text, "member_id", "name", "kind", "trigger"), cols(Time, "first_seen"), cols(NullTime, "removed_at"))},
	{Name: "deliveries", OrderBy: "tenant_id, channel_id, member_id", Columns: join(cols(Text, "tenant_id"), cols(Int, "channel_id"),
		cols(Text, "member_id"), cols(NullTime, "last_sent_at"), cols(Int, "pending_from_seq"), cols(NullTime, "hour_window_start"), cols(Int, "hour_count", "last_hop"))},
	{Name: "read_cursors", OrderBy: "tenant_id, channel_id, member_id", Columns: join(cols(Text, "tenant_id"), cols(Int, "channel_id"),
		cols(Text, "member_id"), cols(Int, "seq"))},
}

// BackupTableNames lists BackupTables in restore order.
func BackupTableNames() []string {
	out := make([]string, len(BackupTables))
	for i, t := range BackupTables {
		out[i] = t.Name
	}
	return out
}

// Dialect names the store's database: sqlite or postgres.
func (s *Store) Dialect() string {
	if s.pg {
		return "postgres"
	}
	return "sqlite"
}

// ExportBackup calls emit with every row of BackupTables, table by table in
// restore order, from one snapshot (a SQLite read transaction, a Postgres
// repeatable-read one).
func (s *Store) ExportBackup(ctx context.Context, emit func(table string, row map[string]any) error) error {
	opts := &sql.TxOptions{ReadOnly: true}
	if s.pg {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := s.ro.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range BackupTables {
		names := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			names[i] = c.Name
		}
		// Names come from BackupTables, never from input.
		rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(names, ", ")+" FROM "+t.Name+" ORDER BY "+t.OrderBy)
		if err != nil {
			return fmt.Errorf("export %s: %w", t.Name, err)
		}
		if err := exportRows(ctx, rows, t, emit); err != nil {
			return fmt.Errorf("export %s: %w", t.Name, err)
		}
	}
	return nil
}

func exportRows(ctx context.Context, rows *sql.Rows, t BackupTable, emit func(string, map[string]any) error) (err error) {
	defer func() { err = errors.Join(err, rows.Close()) }()
	vals := make([]any, len(t.Columns))
	ptrs := make([]any, len(t.Columns))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		row := make(map[string]any, len(t.Columns))
		for i, c := range t.Columns {
			if row[c.Name], err = portable(c.Kind, vals[i]); err != nil {
				return fmt.Errorf("column %s: %w", c.Name, err)
			}
		}
		if err := emit(t.Name, row); err != nil {
			return err
		}
	}
	return rows.Err()
}

// portable turns a scanned value into its row form.
func portable(k Kind, v any) (any, error) {
	if v == nil {
		switch k {
		case NullTime, NullText, NullInt:
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected NULL")
	}
	if k == Bytes {
		switch x := v.(type) {
		case []byte:
			return base64.StdEncoding.EncodeToString(x), nil
		case string:
			return base64.StdEncoding.EncodeToString([]byte(x)), nil
		}
		return nil, fmt.Errorf("unexpected %T", v)
	}
	if b, ok := v.([]byte); ok {
		v = string(b)
	}
	switch k {
	case NullTime:
		k = Time
	case NullText:
		k = Text
	case NullInt:
		k = Int
	}
	switch x := v.(type) {
	case int64:
		switch k {
		case Int:
			return x, nil
		case Bool:
			if x == 0 || x == 1 {
				return x == 1, nil
			}
		}
	case bool:
		if k == Bool {
			return x, nil
		}
	case time.Time:
		if k == Time {
			return x.UTC().Format(BackupTimeLayout), nil
		}
	case string:
		switch k {
		case Text:
			return x, nil
		case Time:
			at, err := time.Parse(time.RFC3339Nano, x)
			return at.UTC().Format(BackupTimeLayout), err
		}
	}
	return nil, fmt.Errorf("unexpected %T", v)
}

// ImportBackup wipes every tenant's data and inserts the rows next yields
// (io.EOF ends them, tables in restore order) in one transaction, then
// restarts the identity counters. Unless replace, it first checks inside that
// transaction that no table holds a row and returns messages.ErrExists
// otherwise, so check and wipe are atomic.
func (s *Store) ImportBackup(ctx context.Context, replace bool, next func() (string, map[string]any, error)) error {
	return s.Tx(ctx, func(tx *Tx) error {
		names := strings.Join(BackupTableNames(), ", ")
		if tx.pg && names != "" {
			// One statement locks every table in one order, so a writer cannot
			// deadlock with the wipe and a pending commit is seen by the check.
			if _, err := tx.exec(ctx, "LOCK TABLE "+names+" IN ACCESS EXCLUSIVE MODE"); err != nil {
				return err
			}
		}
		// Rows come in id order, and a card may sit under a parent with a higher
		// id, so foreign keys are checked at commit.
		deferFKs := "PRAGMA defer_foreign_keys = ON"
		if tx.pg {
			deferFKs = "SET CONSTRAINTS ALL DEFERRED"
		}
		if _, err := tx.exec(ctx, deferFKs); err != nil {
			return err
		}
		if !replace {
			for _, t := range BackupTables {
				var n int
				// The name comes from BackupTables, never from input.
				if err := tx.row(ctx, "SELECT COUNT(*) FROM (SELECT 1 FROM "+t.Name+" LIMIT 1) t").Scan(&n); err != nil {
					return err
				}
				if n > 0 {
					return fmt.Errorf("the database holds data; replace wipes every tenant first: %w", messages.ErrExists)
				}
			}
		}
		if err := tx.wipe(ctx, names); err != nil {
			return err
		}
		if err := tx.importRows(ctx, next); err != nil {
			return err
		}
		if !tx.pg {
			return nil // AUTOINCREMENT counters follow the inserted ids
		}
		for _, t := range BackupTables {
			if t.Identity == "" {
				continue
			}
			if _, err := tx.exec(ctx, fmt.Sprintf("SELECT setval(pg_get_serial_sequence('%[1]s', '%[2]s'), COALESCE(MAX(%[2]s), 0) + 1, false) FROM %[1]s",
				t.Name, t.Identity)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (tx *Tx) wipe(ctx context.Context, names string) error {
	if tx.pg && names == "" {
		return nil
	}
	if tx.pg {
		_, err := tx.exec(ctx, "TRUNCATE "+names+" RESTART IDENTITY")
		return err
	}
	for _, t := range slices.Backward(BackupTables) {
		if _, err := tx.exec(ctx, "DELETE FROM "+t.Name); err != nil {
			return err
		}
	}
	_, err := tx.exec(ctx, "DELETE FROM sqlite_sequence")
	return err
}

// importRows inserts the rows next yields. Every row must carry exactly the
// table's columns and the tables must come in restore order.
func (tx *Tx) importRows(ctx context.Context, next func() (string, map[string]any, error)) error {
	pos := 0
	var cur *BackupTable
	var stmt *sql.Stmt
	defer func() {
		if stmt != nil {
			_ = stmt.Close()
		}
	}()
	for {
		name, row, err := next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if cur == nil || cur.Name != name {
			for pos < len(BackupTables) && BackupTables[pos].Name != name {
				pos++
			}
			if pos == len(BackupTables) {
				return fmt.Errorf("import: table %q is unknown or out of order: %w", name, messages.ErrInvalid)
			}
			cur = &BackupTables[pos]
			if stmt != nil {
				_ = stmt.Close()
			}
			if stmt, err = tx.tx.PrepareContext(ctx, tx.rewrite(tx.insertSQL(*cur))); err != nil {
				return fmt.Errorf("import %s: %w", name, err)
			}
		}
		args, err := tx.insertArgs(*cur, row)
		if err != nil {
			return fmt.Errorf("import %s: %w: %w", name, messages.ErrInvalid, err)
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return fmt.Errorf("import %s: %w", name, err)
		}
	}
}

func (tx *Tx) insertSQL(t BackupTable) string {
	names := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		names[i] = c.Name
	}
	over := ""
	if tx.pg && t.Identity != "" {
		over = "OVERRIDING SYSTEM VALUE "
	}
	params := strings.TrimSuffix(strings.Repeat("?, ", len(names)), ", ")
	return "INSERT INTO " + t.Name + " (" + strings.Join(names, ", ") + ") " + over + "VALUES (" + params + ")"
}

func (tx *Tx) insertArgs(t BackupTable, row map[string]any) ([]any, error) {
	if len(row) != len(t.Columns) {
		return nil, fmt.Errorf("row has %d columns, want %d", len(row), len(t.Columns))
	}
	args := make([]any, len(t.Columns))
	for i, c := range t.Columns {
		v, ok := row[c.Name]
		if !ok {
			return nil, fmt.Errorf("row lacks column %s", c.Name)
		}
		var err error
		if args[i], err = tx.native(c.Kind, v); err != nil {
			return nil, fmt.Errorf("column %s: %w", c.Name, err)
		}
	}
	return args, nil
}

// native turns a row value into an insert argument. Only the Null kinds take nil.
func (tx *Tx) native(k Kind, v any) (any, error) {
	switch k {
	case NullTime, NullText, NullInt:
		if v == nil {
			return nil, nil
		}
	}
	switch k {
	case NullTime:
		k = Time
	case NullText:
		k = Text
	case NullInt:
		k = Int
	}
	switch x := v.(type) {
	case json.Number:
		if k == Int {
			return x.Int64()
		}
	case int64:
		if k == Int {
			return x, nil
		}
	case bool:
		if k == Bool {
			if tx.pg {
				return x, nil
			}
			if x {
				return int64(1), nil
			}
			return int64(0), nil
		}
	case string:
		switch k {
		case Text:
			return x, nil
		case Bytes:
			return base64.StdEncoding.DecodeString(x)
		case Time:
			at, err := time.Parse(time.RFC3339Nano, x)
			if err != nil || tx.pg {
				return at.UTC(), err
			}
			return at.UTC().Format(sqliteTime), nil
		}
	}
	return nil, fmt.Errorf("unexpected %T", v)
}
