package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrAlreadyBootstrapped = errors.New("an account has already been bootstrapped")

// Bootstrap installs the first local account in a database.
func Bootstrap(ctx context.Context, db *sql.DB, username, password string) error {
	if err := ValidateCredentials(username, password); err != nil {
		return err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return errors.New("cannot create account identifier")
	}
	hash := hashPassword(password)
	if err := insertFirstAccount(ctx, db, id, username, hash); err != nil {
		if errors.Is(err, ErrAlreadyBootstrapped) {
			return ErrAlreadyBootstrapped
		}
		return errors.New("cannot save first account")
	}
	return nil
}

func insertFirstAccount(ctx context.Context, db *sql.DB, id uuid.UUID, username, hash string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The singleton insert serializes bootstrap attempts even when users is empty.
	result, err := tx.ExecContext(ctx, `INSERT INTO auth_bootstrap (id) VALUES (1) ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrAlreadyBootstrapped
	}
	result, err = tx.ExecContext(ctx, `
		INSERT INTO users (id, username, password_hash, created_at)
		SELECT $1, $2, $3, $4 WHERE NOT EXISTS (SELECT 1 FROM users)`,
		id.String(), username, hash, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrAlreadyBootstrapped
	}
	return tx.Commit()
}
