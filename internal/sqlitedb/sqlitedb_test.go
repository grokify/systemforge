package sqlitedb_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/plexusone/systemforge/internal/sqlitedb"
)

func TestForeignKeysAreOn(t *testing.T) {
	file := "file:" + filepath.Join(t.TempDir(), "a.db")
	for dsn, want := range map[string]int{
		file:                                  1,
		file + "?_fk=1":                       1,
		file + "?_foreign_keys=on":            1,
		file + "?_pragma=foreign_keys(1)":     1,
		file + "?_txlock=immediate":           1,
		strings.TrimPrefix(file, "file:"):     1,
		"file::memory:":                       1,
		":memory:":                            1,
		"file:x?mode=memory&cache=shared":     1,
		file + "?_fk=0":                       0,
		file + "?_pragma=foreign_keys%280%29": 0,
	} {
		db, err := sqlitedb.Open(dsn)
		if err != nil {
			t.Fatalf("%s: %v", dsn, err)
		}
		// Each connection of the pool, not only the first.
		for range 3 {
			c, err := db.Conn(t.Context())
			if err != nil {
				t.Fatalf("%s: %v", dsn, err)
			}
			var on int
			if err := c.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&on); err != nil {
				t.Fatalf("%s: %v", dsn, err)
			}
			if on != want {
				t.Errorf("%s: foreign_keys = %d, want %d", dsn, on, want)
			}
			defer func() {
				if err := c.Close(); err != nil {
					t.Error(err)
				}
			}()
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestOptions(t *testing.T) {
	db, err := sqlitedb.Open("file:" + filepath.Join(t.TempDir(), "a.db") + "?_journal_mode=WAL&_busy_timeout=1234&_synchronous=FULL&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	for pragma, want := range map[string]string{"journal_mode": "wal", "busy_timeout": "1234", "synchronous": "2"} {
		var got string
		if err := db.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %s, want %s", pragma, got, want)
		}
	}
}

func TestUnknownOptionsAreRefused(t *testing.T) {
	for _, dsn := range []string{"file:x?_foreign_key=1", "file:x?_auth", "file:x?_loc=auto", "file:x?_fk=1);DROP", "file:x?_fk=", "file:x?%zz"} {
		if _, err := sqlitedb.DSN(dsn); err == nil {
			t.Errorf("%s was accepted", dsn)
		}
	}
}

// Times order as text, in one format, whatever zone they are written in.
func TestTimes(t *testing.T) {
	db, err := sqlitedb.Open("file:" + filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE t (at datetime)"); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 30, 12, 0, 0, 123456000, time.UTC)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO t VALUES (?)", at); err != nil {
		t.Fatal(err)
	}
	var text string
	if err := db.QueryRowContext(t.Context(), "SELECT CAST(at AS TEXT) FROM t").Scan(&text); err != nil {
		t.Fatal(err)
	}
	if text != "2026-11-30 12:00:00.123456+00:00" {
		t.Errorf("stored as %q", text)
	}
	var got time.Time
	if err := db.QueryRowContext(t.Context(), "SELECT at FROM t WHERE at > ? AND at <= ?", at.Add(-time.Second), at).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if !got.Equal(at) {
		t.Errorf("read %v, want %v", got, at)
	}
}
