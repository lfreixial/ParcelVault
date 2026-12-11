package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lfreixial/ParcelVault/internal/api"
	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/config"
	"github.com/lfreixial/ParcelVault/internal/database"
	"github.com/lfreixial/ParcelVault/internal/parcels"
	"github.com/lfreixial/ParcelVault/internal/scheduler"
	"github.com/lfreixial/ParcelVault/internal/server"
)

const usage = `Usage:
  parcelvault                     Start the HTTP server.
  parcelvault bootstrap USERNAME  Create the first account. The password is read
                                  from a hidden prompt or the first line of stdin.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// cli dispatches a command and returns its exit status. Only the server writes
// structured logs; operator commands print plain messages.
func cli(ctx context.Context, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 0:
		return serve(ctx, stderr)
	case len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help"):
		fmt.Fprint(stdout, usage)
		return 0
	case len(args) == 2 && args[0] == "bootstrap":
		err := bootstrap(ctx, args[1], stdin, stderr)
		switch {
		case errors.Is(err, errInterrupted):
			fmt.Fprintln(stderr, "parcelvault: interrupted")
			return 130
		case err != nil:
			fmt.Fprintf(stderr, "parcelvault: %v\n", err)
			return 1
		}
		return 0
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
}

func serve(ctx context.Context, stderr io.Writer) int {
	var level slog.LevelVar
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: &level}))
	if err := run(ctx, logger, &level); err != nil {
		logger.Error("application stopped", "reason", err.Error())
		return 1
	}
	return 0
}

func run(ctx context.Context, logger *slog.Logger, level *slog.LevelVar) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	level.Set(cfg.LogLevel)
	db, err := openDatabase(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return errors.New("cannot bind HTTP listener")
	}
	var provider scheduler.Provider
	if cfg.EnableFakeCourier {
		provider = scheduler.DemoProvider{}
	}
	refreshes := scheduler.New(db, provider, time.Now)
	worker, cancelWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		refreshes.Run(worker, func() { logger.Warn("parcel refresh worker failed") })
	}()
	defer func() {
		cancelWorker()
		<-workerDone
	}()
	handler := api.New(func(request context.Context) bool {
		probe, cancel := context.WithTimeout(request, time.Second)
		defer cancel()
		return ctx.Err() == nil && db.PingContext(probe) == nil
	}, auth.New(db), parcels.New(db), refreshes)
	return server.Run(ctx, ln, handler, cfg.ShutdownTimeout, logger)
}

func openDatabase(ctx context.Context, cfg config.Config) (*sql.DB, error) {
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := database.Open(startup, cfg.DatabaseDriver, cfg.DatabaseSource)
	if err != nil {
		return nil, err
	}
	if err := database.Migrate(startup, db, cfg.DatabaseDriver); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
