package main

import (
	"context"
	"database/sql"
	"errors"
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
	"github.com/lfreixial/ParcelVault/internal/server"
)

func main() {
	var level slog.LevelVar
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: &level}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger, &level, os.Args[1:]); err != nil {
		logger.Error("application stopped", "reason", err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, level *slog.LevelVar, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	level.Set(cfg.LogLevel)
	if len(args) != 0 {
		if len(args) == 2 && args[0] == "bootstrap" {
			return bootstrap(ctx, cfg, args[1], os.Stdin, os.Stderr)
		}
		return errors.New("usage: parcelvault [bootstrap USERNAME]")
	}
	db, err := openDatabase(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	key, err := auth.LoadSigningKey(cfg.AuthSigningKeyFile)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return errors.New("cannot bind HTTP listener")
	}
	handler := api.New(func(request context.Context) bool {
		probe, cancel := context.WithTimeout(request, time.Second)
		defer cancel()
		return ctx.Err() == nil && db.PingContext(probe) == nil
	}, auth.New(db, key), parcels.New(db))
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
