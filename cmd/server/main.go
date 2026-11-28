package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	logger := config.NewLogger(cfg)
	logger.Info("starting server", "config", cfg)
	if cfg.SessionSecretGenerated {
		logger.Warn("SESSION_SECRET was generated for this process; sessions will not survive restart")
	}

	dataStore, err := store.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() {
		if err := dataStore.Close(); err != nil {
			logger.Error("close store", "error", err)
		}
	}()

	if count, err := dataStore.MarkInterruptedJobs(context.Background()); err != nil {
		return fmt.Errorf("mark interrupted jobs on startup: %w", err)
	} else if count > 0 {
		logger.Info("marked interrupted jobs on startup", "count", count)
	}

	sessions, err := crypto.NewSessionManager(cfg.SessionSecret, cfg.IsProduction())
	if err != nil {
		return fmt.Errorf("initialize sessions: %w", err)
	}
	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           web.NewRouter(web.Dependencies{Config: cfg, Logger: logger, Store: dataStore, Sessions: sessions}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", server.Addr)
		serveErr <- server.ListenAndServe()
	}()

	var result error
	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			result = fmt.Errorf("serve HTTP: %w", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		result = errors.Join(result, fmt.Errorf("shutdown HTTP server: %w", err))
	}
	if count, err := dataStore.MarkInterruptedJobs(context.Background()); err != nil {
		result = errors.Join(result, fmt.Errorf("mark interrupted jobs on shutdown: %w", err))
	} else if count > 0 {
		logger.Info("marked interrupted jobs on shutdown", "count", count)
	}
	return result
}
