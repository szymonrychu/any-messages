package cli_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/cli"
	"github.com/szymonrychu/any-messages/internal/messages"
)

func TestAdminRoundTripOfTheEmptySchema(t *testing.T) {
	src := newSession(t, "")
	archive := filepath.Join(t.TempDir(), "b.tar.gz")
	out := src.mustRun("admin", "export", "--out", archive)
	if !strings.Contains(out, "0 tables, 0 rows (sqlite, schema 1)") {
		t.Fatalf("export out %q", out)
	}
	dst := newSession(t, "")
	if out := dst.mustRun("admin", "import", archive); !strings.Contains(out, "(sqlite, schema 1)") {
		t.Fatalf("import out %q", out)
	}
	dst.mustRun("admin", "import", "--replace", archive)
}

func TestAdminRefusesNonAdminWithoutTouchingTheDatabase(t *testing.T) {
	dir := t.TempDir()
	s := newSession(t, "database: {url: 'file:"+filepath.Join(dir, "x.db")+"'}\nlocal: {principal: {subject: dev, groups: [dev]}}\naccess: {writers: [dev], admins: [ops]}\n")
	out := filepath.Join(dir, "b.tar.gz")
	if _, err := s.run("admin", "export", "--out", out); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("err %v", err)
	}
	for _, f := range []string{"x.db", "b.tar.gz"} {
		if _, err := os.Stat(filepath.Join(dir, f)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s exists after a refused run: %v", f, err)
		}
	}
}

func TestAdminRefusesRemote(t *testing.T) {
	_, _, err := run(t, "remote: {url: 'https://messages.example.com'}\n", "admin", "import", "x.tar.gz")
	if cli.ExitCode(err) != cli.ExitConfig {
		t.Fatalf("err %v", err)
	}
}

func TestAdminImportRejectsGarbage(t *testing.T) {
	s := newSession(t, "")
	bad := filepath.Join(t.TempDir(), "bad.tar.gz")
	if err := os.WriteFile(bad, []byte("not an archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.run("admin", "import", bad); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("err %v", err)
	}
}
