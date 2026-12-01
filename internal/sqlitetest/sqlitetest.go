// Package sqlitetest opens SQLite databases for tests. What depends on
// PostgreSQL, such as locks and row-level security, is tested with
// internal/pgtest.
package sqlitetest

import (
	"database/sql"
	"path/filepath"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/plexusone/systemforge/identity/ent"
	"github.com/plexusone/systemforge/identity/ent/enttest"
	"github.com/plexusone/systemforge/internal/sqlitedb"
)

// Memory is the DSN of an in-memory database that no other test shares. A
// connection waits without a limit for a table another has locked, so a test
// that uses a second connection inside a transaction would never end: it uses
// File.
func Memory() string { return "file:" + uuid.NewString() + "?mode=memory&cache=shared" }

// File is the DSN of a database file of the test's own. A connection that
// finds it locked fails at once, as a test that interleaves two transactions
// needs.
func File(t testing.TB) string {
	t.Helper()
	return "file:" + filepath.Join(t.TempDir(), "test.db") + "?_journal_mode=WAL&_busy_timeout=0"
}

// Open opens dsn, which sqlitedb reads. The caller closes it.
func Open(t testing.TB, dsn string) *sql.DB {
	t.Helper()
	db, err := sqlitedb.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// Client opens dsn and creates the identity schema in it, as enttest.Open
// does. The caller closes it.
func Client(t testing.TB, dsn string) *ent.Client {
	t.Helper()
	return enttest.NewClient(t, enttest.WithOptions(ent.Driver(entsql.OpenDB(dialect.SQLite, Open(t, dsn)))))
}
