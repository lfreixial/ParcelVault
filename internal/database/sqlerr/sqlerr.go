// Package sqlerr classifies driver errors without coupling callers to a driver.
package sqlerr

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Unique identifies one UNIQUE constraint in both dialects. PostgreSQL reports
// the constraint name, while SQLite reports only the table and columns.
type Unique struct {
	Name    string
	Table   string
	Columns []string
}

// Violated reports whether err was caused by this constraint.
func (u Unique) Violated(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code == "23505" && pg.ConstraintName == u.Name
	}
	var lite *sqlite.Error
	if !errors.As(err, &lite) || lite.Code() != sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return false
	}
	// SQLite formats the message as "UNIQUE constraint failed: t.a, t.b".
	_, failed, found := strings.Cut(lite.Error(), "UNIQUE constraint failed: ")
	failed, _, _ = strings.Cut(failed, " (")
	return found && failed == u.sqliteColumns()
}

func (u Unique) sqliteColumns() string {
	qualified := make([]string, len(u.Columns))
	for i, column := range u.Columns {
		qualified[i] = u.Table + "." + column
	}
	return strings.Join(qualified, ", ")
}
