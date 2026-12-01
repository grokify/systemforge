// Package sqlitedb opens SQLite databases with modernc.org/sqlite, which is
// pure Go: no part of SystemForge needs cgo.
package sqlitedb

import (
	"database/sql"
	"fmt"
	"net/url"
	"slices"
	"strings"

	_ "modernc.org/sqlite" // registers the driver
)

// Driver is the database/sql driver's name. Ent's dialect is
// dialect.SQLite ("sqlite3") whatever the driver.
const Driver = "sqlite"

// pragmas are the connection options that set a pragma, by the names
// go-sqlite3 gave them, which existing configurations use.
var pragmas = map[string]string{
	"_fk": "foreign_keys", "_foreign_keys": "foreign_keys",
	"_timeout": "busy_timeout", "_busy_timeout": "busy_timeout",
	"_journal": "journal_mode", "_journal_mode": "journal_mode",
	"_sync": "synchronous", "_synchronous": "synchronous",
}

// passed are the options handed to SQLite and the driver as they are.
var passed = []string{"mode", "cache", "immutable", "nolock", "vfs", "_txlock", "_pragma"}

// DSN returns dsn for the driver. It accepts go-sqlite3's options for
// foreign keys, the busy timeout, the journal mode, synchronous and the
// transaction lock, and refuses an option it does not know: the driver would
// ignore it, so a setting such as foreign keys could be lost without a word.
// Foreign keys are on unless the DSN turns them off, and times are stored in
// SQLite's own format, as go-sqlite3 stores them.
func DSN(dsn string) (string, error) {
	path, query, _ := strings.Cut(dsn, "?")
	given, err := url.ParseQuery(query)
	if err != nil {
		return "", fmt.Errorf("sqlitedb: options: %w", err)
	}
	out := url.Values{}
	foreignKeys := false
	for name, values := range given {
		pragma, isPragma := pragmas[name]
		for _, v := range values {
			switch {
			case isPragma:
				if strings.ContainsAny(v, "();") || v == "" {
					return "", fmt.Errorf("sqlitedb: option %s has an invalid value %q", name, v)
				}
				out.Add("_pragma", pragma+"("+v+")")
				foreignKeys = foreignKeys || pragma == "foreign_keys"
			case slices.Contains(passed, name):
				out.Add(name, v)
				foreignKeys = foreignKeys || name == "_pragma" && strings.HasPrefix(strings.TrimSpace(strings.ToLower(v)), "foreign_keys")
			default:
				return "", fmt.Errorf("sqlitedb: unknown option %q", name)
			}
		}
	}
	if !foreignKeys {
		out.Add("_pragma", "foreign_keys(1)")
	}
	// A busy timeout applies before the pragmas that may need to wait.
	slices.SortStableFunc(out["_pragma"], func(a, b string) int {
		rank := func(s string) int {
			if strings.HasPrefix(s, "busy_timeout") {
				return 0
			}
			return 1
		}
		return rank(a) - rank(b)
	})
	out.Set("_time_format", "sqlite")
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		path = "file:" + path
	}
	return path + "?" + out.Encode(), nil
}

// Open opens dsn, as DSN reads it, without connecting.
func Open(dsn string) (*sql.DB, error) {
	d, err := DSN(dsn)
	if err != nil {
		return nil, err
	}
	return sql.Open(Driver, d)
}
