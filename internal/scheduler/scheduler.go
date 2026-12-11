// Package scheduler persists parcel refreshes and processes them in the background.
package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	pollInterval    = time.Second
	leaseDuration   = 30 * time.Second
	providerTimeout = 10 * time.Second
	quotaWindow     = time.Minute
	quotaLimit      = 10
)

var (
	ErrNotFound    = errors.New("parcel not found")
	ErrUnavailable = errors.New("tracking unavailable for courier")
)

// Provider refreshes parcels for one courier. RetryAfter is used when Track fails.
type Provider interface {
	Courier() string
	Track(ctx context.Context, trackingNumber string) (Result, error)
}

type Result struct {
	Status     string
	RetryAfter time.Duration
}

// DemoProvider returns sample tracking data without talking to any courier.
type DemoProvider struct{}

func (DemoProvider) Courier() string { return "fake" }

func (DemoProvider) Track(context.Context, string) (Result, error) {
	return Result{Status: "in_transit"}, nil
}

type Scheduler struct {
	db       *sql.DB
	provider Provider
	now      func() time.Time
}

func New(db *sql.DB, provider Provider, now func() time.Time) *Scheduler {
	return &Scheduler{db: db, provider: provider, now: now}
}

// Run processes at most one job at a time until the server context is cancelled.
func (s *Scheduler) Run(ctx context.Context, reportError func()) {
	if s.provider == nil {
		return
	}
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for ctx.Err() == nil {
		if err := s.Step(ctx); err != nil && ctx.Err() == nil {
			reportError()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Step claims and processes one due job. Provider I/O happens outside the database transaction.
func (s *Scheduler) Step(ctx context.Context) error {
	if s.provider == nil {
		return nil
	}
	job, err := s.claim(ctx)
	if err != nil || job == nil {
		return err
	}
	call, cancel := context.WithTimeout(ctx, providerTimeout)
	result, err := s.provider.Track(call, job.trackingNumber)
	timedOut := call.Err() != nil
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || timedOut || !validStatus(result.Status) {
		delay := max(retryDelay(job.failures), result.RetryAfter)
		return s.retry(ctx, job, delay)
	}
	return s.complete(ctx, job, result.Status)
}

func retryDelay(failures int) time.Duration {
	return min(15*time.Minute, 15*time.Second<<min(failures, 6))
}

func validStatus(status string) bool {
	switch status {
	case "unknown", "label_created", "in_transit", "out_for_delivery", "delivery_attempted",
		"awaiting_collection", "delayed", "delivered", "cancelled", "returned":
		return true
	default:
		return false
	}
}
