// Package parcels stores locally managed parcels.
package parcels

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lfreixial/ParcelVault/internal/database/sqlerr"
	"github.com/lfreixial/ParcelVault/internal/ids"
)

var (
	ErrInvalid  = errors.New("invalid parcel input")
	ErrNotFound = errors.New("parcel not found")
	ErrConflict = errors.New("parcel already exists for this courier and tracking number")

	courierPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	trackingPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,127}$`)
)

type Parcel struct {
	ID              string     `json:"id"`
	Courier         string     `json:"courier"`
	TrackingNumber  string     `json:"tracking_number"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	LastRefreshedAt *time.Time `json:"last_refreshed_at,omitempty"`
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

const columns = "id, courier, tracking_number, status, created_at, updated_at, last_refreshed_at"

func (s *Store) Create(ctx context.Context, owner, courier, tracking string) (Parcel, error) {
	if !validChanges(Changes{&courier, &tracking}) {
		return Parcel{}, ErrInvalid
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Parcel{}, err
	}
	now := time.Now().UnixMicro()
	return scanParcel(s.db.QueryRowContext(ctx, `
		INSERT INTO parcels (id, owner_id, courier, tracking_number, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $5)
		RETURNING `+columns, id.String(), owner, courier, tracking, now))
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
	if !ids.IsV7(id) {
		return Parcel{}, ErrNotFound
	}
	return scanParcel(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM parcels WHERE owner_id = $1 AND id = $2", owner, id))
}

func (s *Store) Update(ctx context.Context, owner, id string, changes Changes) (Parcel, error) {
	if !ids.IsV7(id) {
		return Parcel{}, ErrNotFound
	}
	if !validChanges(changes) {
		return Parcel{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Parcel{}, err
	}
	defer tx.Rollback()
	p, err := scanParcel(tx.QueryRowContext(ctx, `
		UPDATE parcels SET courier = COALESCE($1, courier), tracking_number = COALESCE($2, tracking_number),
			status = 'unknown', last_refreshed_at = NULL,
			updated_at = CASE WHEN updated_at < $3 THEN $3 ELSE updated_at END
		WHERE owner_id = $4 AND id = $5
		  AND (courier <> COALESCE($1, courier) OR tracking_number <> COALESCE($2, tracking_number))
		RETURNING `+columns, changes.Courier, changes.TrackingNumber, time.Now().UnixMicro(), owner, id))
	if errors.Is(err, ErrNotFound) {
		return scanParcel(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM parcels WHERE owner_id = $1 AND id = $2", owner, id))
	}
	if err != nil {
		return Parcel{}, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM refresh_jobs WHERE parcel_id = $1", id); err != nil {
		return Parcel{}, err
	}
	if err := tx.Commit(); err != nil {
		return Parcel{}, err
	}
	return p, nil
}

func (s *Store) Delete(ctx context.Context, owner, id string) error {
	if !ids.IsV7(id) {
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
	if err != nil || !found || !ids.IsV7(id) {
		return 0, "", ErrInvalid
	}
	return micros, id, nil
}

func scanParcel(row interface{ Scan(...any) error }) (Parcel, error) {
	var p Parcel
	var created, updated int64
	var lastRefreshed sql.NullInt64
	err := row.Scan(&p.ID, &p.Courier, &p.TrackingNumber, &p.Status, &created, &updated, &lastRefreshed)
	if errors.Is(err, sql.ErrNoRows) {
		return Parcel{}, ErrNotFound
	}
	if err != nil {
		return Parcel{}, parcelError(err)
	}
	p.CreatedAt = time.UnixMicro(created).UTC()
	p.UpdatedAt = time.UnixMicro(updated).UTC()
	if lastRefreshed.Valid {
		refreshed := time.UnixMicro(lastRefreshed.Int64).UTC()
		p.LastRefreshedAt = &refreshed
	}
	return p, nil
}

// ownerTrackingKey mirrors parcels_owner_courier_tracking_key in migrations 00003.
var ownerTrackingKey = sqlerr.Unique{
	Name:    "parcels_owner_courier_tracking_key",
	Table:   "parcels",
	Columns: []string{"owner_id", "courier", "tracking_number"},
}

func parcelError(err error) error {
	if ownerTrackingKey.Violated(err) {
		return ErrConflict
	}
	return err
}
