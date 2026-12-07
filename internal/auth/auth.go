// Package auth manages local account authentication and persistent sessions.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/lfreixial/ParcelVault/internal/ids"
)

const (
	sessionLifetime = 30 * 24 * time.Hour
	idleTimeout     = 7 * 24 * time.Hour
	touchInterval   = time.Minute
	tokenSize       = 32
)

var (
	ErrUnauthorized = errors.New("invalid credentials or session")
	ErrLoginLimited = errors.New("login limit reached")
)

type Tokens struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

type Service struct {
	db        *sql.DB
	clock     func() time.Time
	attempts  loginLimiter
	hashSlots chan struct{}
}

func New(db *sql.DB) *Service {
	return &Service{db: db, clock: time.Now, hashSlots: make(chan struct{}, 2)}
}

func (s *Service) Login(ctx context.Context, username, password string) (Tokens, error) {
	if err := ValidateCredentials(username, password); err != nil {
		return Tokens{}, err
	}
	if !s.attempts.allow(username, s.clock()) {
		return Tokens{}, ErrLoginLimited
	}
	userID, err := s.checkPassword(ctx, username, password)
	if err != nil {
		return Tokens{}, err
	}
	return s.startSession(ctx, userID)
}

func (s *Service) checkPassword(ctx context.Context, username, password string) (string, error) {
	select {
	case s.hashSlots <- struct{}{}:
		defer func() { <-s.hashSlots }()
	case <-ctx.Done():
		return "", ctx.Err()
	}

	var userID, hash string
	err := s.db.QueryRowContext(ctx, `SELECT id, password_hash FROM users WHERE username = $1`, username).Scan(&userID, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !verifyPassword(password, hash) || !ids.IsV7(userID) {
		return "", ErrUnauthorized
	}
	return userID, nil
}

func (s *Service) startSession(ctx context.Context, userID string) (Tokens, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Tokens{}, err
	}
	now := s.clock()
	var raw [tokenSize]byte
	rand.Read(raw[:])
	hash := sha256.Sum256(raw[:])

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tokens{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= $1 OR last_used_at <= $2`,
		now.UnixMicro(), now.Add(-idleTimeout).UnixMicro()); err != nil {
		return Tokens{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, expires_at, last_used_at)
		VALUES ($1, $2, $3, $4, $5)`, id.String(), userID, hash[:], now.Add(sessionLifetime).UnixMicro(), now.UnixMicro()); err != nil {
		return Tokens{}, err
	}
	if err := tx.Commit(); err != nil {
		return Tokens{}, err
	}
	return Tokens{
		AccessToken: base64.RawURLEncoding.EncodeToString(raw[:]),
		TokenType:   "Bearer",
		ExpiresIn:   int64(sessionLifetime / time.Second),
	}, nil
}

const activeSession = `token_hash = $1 AND revoked_at IS NULL AND expires_at > $2 AND last_used_at > $3`

// Authenticate returns the account ID for a live session and records activity at most once per minute.
func (s *Service) Authenticate(ctx context.Context, accessToken string) (string, error) {
	hash, err := hashToken(accessToken)
	if err != nil {
		return "", err
	}
	now := s.clock()
	var owner string
	var lastUsed int64
	err = s.db.QueryRowContext(ctx, `SELECT user_id, last_used_at FROM sessions WHERE `+activeSession,
		hash[:], now.UnixMicro(), now.Add(-idleTimeout).UnixMicro()).Scan(&owner, &lastUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}

	touchBefore := now.Add(-touchInterval).UnixMicro()
	if lastUsed <= touchBefore {
		// Recheck the cutoff in the write so concurrent requests cannot all update the timestamp.
		_, err = s.db.ExecContext(ctx, `UPDATE sessions SET last_used_at = $2 WHERE `+activeSession+` AND last_used_at <= $4`,
			hash[:], now.UnixMicro(), now.Add(-idleTimeout).UnixMicro(), touchBefore)
		if err != nil {
			return "", err
		}
	}
	return owner, nil
}

func (s *Service) Logout(ctx context.Context, accessToken string) error {
	hash, err := hashToken(accessToken)
	if err != nil {
		return err
	}
	now := s.clock()
	result, err := s.db.ExecContext(ctx, `UPDATE sessions SET revoked_at = $2 WHERE `+activeSession,
		hash[:], now.UnixMicro(), now.Add(-idleTimeout).UnixMicro())
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err == nil && updated == 0 {
		return ErrUnauthorized
	}
	return err
}

func hashToken(token string) ([sha256.Size]byte, error) {
	encoding := base64.RawURLEncoding.Strict()
	if len(token) != encoding.EncodedLen(tokenSize) {
		return [sha256.Size]byte{}, ErrUnauthorized
	}
	var raw [tokenSize]byte
	n, err := encoding.Decode(raw[:], []byte(token))
	if err != nil || n != len(raw) {
		return [sha256.Size]byte{}, ErrUnauthorized
	}
	return sha256.Sum256(raw[:]), nil
}
