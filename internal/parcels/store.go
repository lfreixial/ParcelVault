// Package parcels stores locally managed parcels.
package parcels

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrInvalid  = errors.New("invalid parcel input")
	ErrNotFound = errors.New("parcel not found")
	ErrConflict = errors.New("parcel create key conflicts with an earlier request")

	courierPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	trackingPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,127}$`)
	keyPattern      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

type Parcel struct {
	ID             string    `json:"id"`
	Courier        string    `json:"courier"`
	TrackingNumber string    `json:"tracking_number"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type Changes struct {
	Courier, TrackingNumber *string
}

type Page struct {
	Items      []Parcel `json:"items"`
	NextCursor string   `json:"next_cursor,omitempty"`
}

type Store struct {
	db *sql.DB
}

func New(db *sql.DB) *Store {
	return &Store{db: db}
}

const columns = "id, courier, tracking_number, status, created_at, updated_at"

func (s *Store) Create(ctx context.Context, owner, courier, tracking string, key *string) (Parcel, error) {
	if !validChanges(Changes{&courier, &tracking}) || (key != nil && !keyPattern.MatchString(*key)) {
		return Parcel{}, ErrInvalid
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Parcel{}, err
	}
	var fingerprint *string
	if key != nil {
		hash := sha256.Sum256([]byte(courier + "\x00" + tracking))
		encoded := hex.EncodeToString(hash[:])
		fingerprint = &encoded
	}
	now := time.Now().UnixMicro()
	p, err := scanParcel(s.db.QueryRowContext(ctx, `
		INSERT INTO parcels (id, owner_id, courier, tracking_number, created_at, updated_at, create_key, create_fingerprint)
		VALUES ($1, $2, $3, $4, $5, $5, $6, $7)
		ON CONFLICT (owner_id, create_key) DO UPDATE SET create_key = excluded.create_key
		WHERE parcels.create_fingerprint = excluded.create_fingerprint
		RETURNING `+columns, id.String(), owner, courier, tracking, now, key, fingerprint))
	if errors.Is(err, ErrNotFound) {
		return Parcel{}, ErrConflict
	}
	return p, err
}

func (s *Store) List(ctx context.Context, owner string, limit int, cursor string) (Page, error) {
	if limit < 1 || limit > 100 {
		return Page{}, ErrInvalid
	}
	query := "SELECT " + columns + " FROM parcels WHERE owner_id = $1"
	args := []any{owner, limit + 1}
	if cursor != "" {
		createdAt, id, err := decodeCursor(cursor)
		if err != nil {
			return Page{}, err
		}
		query += " AND (created_at, id) < ($3, $4)"
		args = append(args, createdAt, id)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY created_at DESC, id DESC LIMIT $2", args...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()

	page := Page{Items: make([]Parcel, 0, limit)}
	for rows.Next() {
		p, err := scanParcel(rows)
		if err != nil {
			return Page{}, err
		}
		if len(page.Items) == limit {
			last := page.Items[limit-1]
			data := strconv.FormatInt(last.CreatedAt.UnixMicro(), 10) + ":" + last.ID
			page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(data))
			break
		}
		page.Items = append(page.Items, p)
	}
	return page, rows.Err()
}

func (s *Store) Get(ctx context.Context, owner, id string) (Parcel, error) {
	if !validID(id) {
		return Parcel{}, ErrNotFound
	}
	return scanParcel(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM parcels WHERE owner_id = $1 AND id = $2", owner, id))
}

func (s *Store) Update(ctx context.Context, owner, id string, changes Changes) (Parcel, error) {
	if !validID(id) {
		return Parcel{}, ErrNotFound
	}
	if !validChanges(changes) {
		return Parcel{}, ErrInvalid
	}
	return scanParcel(s.db.QueryRowContext(ctx, `
		UPDATE parcels SET courier = COALESCE($1, courier), tracking_number = COALESCE($2, tracking_number),
			updated_at = CASE WHEN updated_at < $3 THEN $3 ELSE updated_at END
		WHERE owner_id = $4 AND id = $5
		RETURNING `+columns, changes.Courier, changes.TrackingNumber, time.Now().UnixMicro(), owner, id))
}

func (s *Store) Delete(ctx context.Context, owner, id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	result, err := s.db.ExecContext(ctx, "DELETE FROM parcels WHERE owner_id = $1 AND id = $2", owner, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return ErrNotFound
	}
	return err
}

func validChanges(c Changes) bool {
	return (c.Courier != nil || c.TrackingNumber != nil) &&
		(c.Courier == nil || courierPattern.MatchString(*c.Courier)) &&
		(c.TrackingNumber == nil || trackingPattern.MatchString(*c.TrackingNumber))
}

func validID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.Version() == 7 && id.Variant() == uuid.RFC4122 && id.String() == value
}

func decodeCursor(cursor string) (int64, string, error) {
	if len(cursor) > 128 {
		return 0, "", ErrInvalid
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil {
		return 0, "", ErrInvalid
	}
	created, id, found := strings.Cut(string(data), ":")
	micros, err := strconv.ParseInt(created, 10, 64)
	if err != nil || !found || !validID(id) {
		return 0, "", ErrInvalid
	}
	return micros, id, nil
}

func scanParcel(row interface{ Scan(...any) error }) (Parcel, error) {
	var p Parcel
	var created, updated int64
	err := row.Scan(&p.ID, &p.Courier, &p.TrackingNumber, &p.Status, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Parcel{}, ErrNotFound
	}
	if err != nil {
		return Parcel{}, err
	}
	p.CreatedAt = time.UnixMicro(created).UTC()
	p.UpdatedAt = time.UnixMicro(updated).UTC()
	return p, nil
}
