// Package sqlerr classifies driver errors without coupling callers to a driver.
package sqlerr

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// IsUniqueViolation reports whether err comes from the named unique constraint
// on PostgreSQL, or from a unique constraint on SQLite, whose errors do not
// carry the constraint name. Keep at most one UNIQUE constraint per SQLite
// table that relies on this.
func IsUniqueViolation(err error, constraint string) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code == "23505" && pg.ConstraintName == constraint
	}
	var lite *sqlite.Error
	return errors.As(err, &lite) && lite.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}
