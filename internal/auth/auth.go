// Package auth manages local account authentication and persistent sessions.
package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/time/rate"
)

const (
	accessLifetime  = 15 * time.Minute
	sessionLifetime = 30 * 24 * time.Hour
	tokenIssuer     = "parcelvault"
	tokenAudience   = "parcelvault-api"
	LoginRetryAfter = 6 * time.Second
)

var (
	ErrUnauthorized   = errors.New("invalid credentials or session")
	ErrLoginLimited   = errors.New("login limit reached")
	ErrInvalidRefresh = errors.New("invalid refresh token format")
)

type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
}

type Service struct {
	db        *sql.DB
	key       ed25519.PrivateKey
	publicKey ed25519.PublicKey
	clock     func() time.Time
	limit     *rate.Limiter
	hashSlots chan struct{}
}

func New(db *sql.DB, key ed25519.PrivateKey) *Service {
	return &Service{
		db: db, key: key, publicKey: key.Public().(ed25519.PublicKey),
		clock: time.Now, limit: rate.NewLimiter(rate.Every(LoginRetryAfter), 5), hashSlots: make(chan struct{}, 2),
	}
}

func (s *Service) Login(ctx context.Context, username, password string) (Tokens, error) {
	if err := ValidateCredentials(username, password); err != nil {
		return Tokens{}, err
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
	default:
		return "", ErrLoginLimited
	}
	if !s.limit.Allow() {
		return "", ErrLoginLimited
	}
	var userID, hash string
	err := s.db.QueryRowContext(ctx, `SELECT id, password_hash FROM users WHERE username = $1`, username).Scan(&userID, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !verifyPassword(password, hash) || !isUUIDv7(userID) {
		return "", ErrUnauthorized
	}
	return userID, nil
}

func (s *Service) startSession(ctx context.Context, userID string) (Tokens, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Tokens{}, err
	}
	now := s.clock().UTC().Truncate(time.Second)
	expires := now.Add(sessionLifetime)
	refresh, hash := newRefreshToken()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tokens{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= $1`, now.Unix()); err != nil {
		return Tokens{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO sessions (id, user_id, expires_at) VALUES ($1, $2, $3)`,
		id.String(), userID, expires.Unix())
	if err != nil {
		return Tokens{}, err
	}
	if err := insertRefreshToken(ctx, tx, id.String(), hash); err != nil {
		return Tokens{}, err
	}
	tokens, err := s.signTokens(userID, id.String(), refresh, now, expires)
	if err != nil {
		return Tokens{}, err
	}
	if err := tx.Commit(); err != nil {
		return Tokens{}, err
	}
	return tokens, nil
}

func (s *Service) Refresh(ctx context.Context, token string) (Tokens, error) {
	encoding := base64.RawURLEncoding.Strict()
	if len(token) != encoding.EncodedLen(32) {
		return Tokens{}, ErrInvalidRefresh
	}
	raw, err := encoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		return Tokens{}, ErrInvalidRefresh
	}
	now := s.clock().UTC().Truncate(time.Second)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tokens{}, err
	}
	defer tx.Rollback()

	hash := refreshHash(raw)
	var sessionID string
	err = tx.QueryRowContext(ctx, `SELECT session_id FROM refresh_tokens WHERE token_hash = $1`, hash).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return Tokens{}, ErrUnauthorized
	}
	if err != nil {
		return Tokens{}, err
	}
	// Lock the session before changing its tokens so rotation and logout serialize.
	var userID string
	var expiresAt int64
	err = tx.QueryRowContext(ctx, `
		UPDATE sessions SET revoked_at = NULL
		WHERE id = $1 AND revoked_at IS NULL AND expires_at > $2
		RETURNING user_id, expires_at`, sessionID, now.Unix()).Scan(&userID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Tokens{}, ErrUnauthorized
	}
	if err != nil {
		return Tokens{}, err
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE refresh_tokens SET used_at = $1 WHERE token_hash = $2 AND used_at IS NULL`, now.Unix(), hash)
	if err != nil {
		return Tokens{}, err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return Tokens{}, err
	}
	if updated == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = $1 WHERE id = $2`, now.Unix(), sessionID); err != nil {
			return Tokens{}, err
		}
		if err := tx.Commit(); err != nil {
			return Tokens{}, err
		}
		return Tokens{}, ErrUnauthorized
	}
	refresh, nextHash := newRefreshToken()
	if err := insertRefreshToken(ctx, tx, sessionID, nextHash); err != nil {
		return Tokens{}, err
	}
	tokens, err := s.signTokens(userID, sessionID, refresh, now, time.Unix(expiresAt, 0))
	if err != nil {
		return Tokens{}, err
	}
	if err := tx.Commit(); err != nil {
		return Tokens{}, err
	}
	return tokens, nil
}

func (s *Service) Logout(ctx context.Context, accessToken string) error {
	claims, err := s.verifyAccessToken(accessToken)
	if err != nil {
		return err
	}
	now := s.clock().Unix()
	result, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET revoked_at = $1
		WHERE id = $2 AND user_id = $3 AND revoked_at IS NULL AND expires_at > $1`,
		now, claims.SessionID, claims.Subject)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err == nil && updated == 0 {
		return ErrUnauthorized
	}
	return err
}

// Authenticate returns the account ID bound to a currently active access token.
func (s *Service) Authenticate(ctx context.Context, accessToken string) (string, error) {
	claims, err := s.verifyAccessToken(accessToken)
	if err != nil {
		return "", err
	}
	var owner string
	err = s.db.QueryRowContext(ctx, `
		SELECT user_id FROM sessions
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > $3`,
		claims.SessionID, claims.Subject, s.clock().Unix()).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	return owner, err
}

type accessClaims struct {
	jwt.RegisteredClaims
	SessionID string `json:"sid"`
}

func (s *Service) signTokens(userID, sessionID, refresh string, now, expires time.Time) (Tokens, error) {
	accessExpires := now.Add(accessLifetime)
	if expires.Before(accessExpires) {
		accessExpires = expires
	}
	claims := accessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: tokenIssuer, Subject: userID, Audience: jwt.ClaimStrings{tokenAudience},
			IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(accessExpires),
		},
		SessionID: sessionID,
	}
	access, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(s.key)
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{AccessToken: access, RefreshToken: refresh, TokenType: "Bearer", ExpiresIn: accessExpires.Unix() - now.Unix()}, nil
}

func (s *Service) verifyAccessToken(accessToken string) (accessClaims, error) {
	var claims accessClaims
	_, err := jwt.ParseWithClaims(accessToken, &claims, func(*jwt.Token) (any, error) {
		return s.publicKey, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(tokenIssuer), jwt.WithAudience(tokenAudience), jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(), jwt.WithTimeFunc(s.clock), jwt.WithStrictDecoding())
	if err != nil || claims.IssuedAt == nil || !isUUIDv7(claims.Subject) || !isUUIDv7(claims.SessionID) {
		return accessClaims{}, ErrUnauthorized
	}
	return claims, nil
}

func isUUIDv7(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.Version() == 7 && id.Variant() == uuid.RFC4122 && id.String() == value
}

func insertRefreshToken(ctx context.Context, tx *sql.Tx, sessionID, hash string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO refresh_tokens (token_hash, session_id) VALUES ($1, $2)`, hash, sessionID)
	return err
}

func newRefreshToken() (token, hash string) {
	var raw [32]byte
	rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:]), refreshHash(raw[:])
}

func refreshHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
