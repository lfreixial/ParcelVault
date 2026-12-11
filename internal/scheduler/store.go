package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/lfreixial/ParcelVault/internal/ids"
)

type job struct {
	parcelID       string
	token          string
	trackingNumber string
	failures       int
}

// Enqueue schedules a refresh of an owned parcel, or accepts an already pending refresh.
func (s *Scheduler) Enqueue(ctx context.Context, owner, parcelID string) error {
	if !ids.IsV7(parcelID) {
		return ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock the parcel while checking its courier and inserting a job, so edits cannot strand work.
	var courier string
	err = tx.QueryRowContext(ctx, `
		UPDATE parcels SET updated_at = updated_at WHERE id = $1 AND owner_id = $2 RETURNING courier`,
		parcelID, owner).Scan(&courier)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if s.provider == nil || courier != s.provider.Courier() {
		return ErrUnavailable
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO refresh_jobs (parcel_id, due_at)
		VALUES ($1, $2)
		ON CONFLICT (parcel_id) DO NOTHING`, parcelID, s.now().UnixMicro())
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Scheduler) claim(ctx context.Context) (*job, error) {
	now := s.now()
	token, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	j := job{token: token.String()}
	err = tx.QueryRowContext(ctx, `
		UPDATE refresh_jobs SET lease_token = $2, lease_until = $3
		WHERE parcel_id = (
		    SELECT j.parcel_id FROM refresh_jobs j JOIN parcels p ON p.id = j.parcel_id
		    WHERE j.due_at <= $1 AND (j.lease_until IS NULL OR j.lease_until <= $1) AND p.courier = $4
		    ORDER BY j.due_at, j.parcel_id LIMIT 1
		) AND due_at <= $1 AND (lease_until IS NULL OR lease_until <= $1)
		RETURNING parcel_id, failures`,
		now.UnixMicro(), j.token, now.Add(leaseDuration).UnixMicro(), s.provider.Courier()).Scan(&j.parcelID, &j.failures)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT tracking_number FROM parcels WHERE id = $1`, j.parcelID).Scan(&j.trackingNumber); err != nil {
		return nil, err
	}
	window := now.Truncate(quotaWindow)
	usage, err := tx.ExecContext(ctx, `
		INSERT INTO courier_usage (courier, window_start, consumed) VALUES ($1, $2, 1)
		ON CONFLICT (courier) DO UPDATE SET window_start = excluded.window_start,
		    consumed = CASE WHEN courier_usage.window_start < excluded.window_start THEN 1 ELSE courier_usage.consumed + 1 END
		WHERE courier_usage.window_start < excluded.window_start
		    OR (courier_usage.window_start = excluded.window_start AND courier_usage.consumed < $3)`,
		s.provider.Courier(), window.UnixMicro(), quotaLimit)
	if err != nil {
		return nil, err
	}
	charged, err := usage.RowsAffected()
	if err != nil {
		return nil, err
	}
	if charged == 0 {
		// A later stored window can also occur if a host clock moves back.
		var start int64
		if err := tx.QueryRowContext(ctx, `SELECT window_start FROM courier_usage WHERE courier = $1`, s.provider.Courier()).Scan(&start); err != nil {
			return nil, err
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE refresh_jobs SET due_at = $2, lease_token = NULL, lease_until = NULL WHERE parcel_id = $1`,
			j.parcelID, start+quotaWindow.Microseconds())
		if err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &j, nil
}

func (s *Scheduler) retry(ctx context.Context, j *job, delay time.Duration) error {
	now := s.now()
	_, err := s.db.ExecContext(ctx, `
		UPDATE refresh_jobs SET failures = failures + 1, due_at = $4, lease_token = NULL, lease_until = NULL
		WHERE parcel_id = $1 AND lease_token = $2 AND lease_until > $3`,
		j.parcelID, j.token, now.UnixMicro(), now.Add(delay).UnixMicro())
	return err
}

func (s *Scheduler) complete(ctx context.Context, j *job, status string) error {
	now := s.now().UnixMicro()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Parcel edits also lock the parcel before changing its refresh job.
	_, err = tx.ExecContext(ctx, `
		UPDATE parcels SET status = $4, last_refreshed_at = $3,
		    updated_at = CASE WHEN updated_at < $3 THEN $3 ELSE updated_at END
		WHERE id = $1 AND EXISTS (
		    SELECT 1 FROM refresh_jobs WHERE parcel_id = $1 AND lease_token = $2 AND lease_until > $3
		)`, j.parcelID, j.token, now, status)
	if err != nil {
		return err
	}
	finished, err := tx.ExecContext(ctx, `
		DELETE FROM refresh_jobs WHERE parcel_id = $1 AND lease_token = $2 AND lease_until > $3`,
		j.parcelID, j.token, now)
	if err != nil {
		return err
	}
	count, err := finished.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	return tx.Commit()
}
