package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web"
	"github.com/dusaan-m/scoring-scraper/internal/worker"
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runWithContext(ctx, cfg, nil)
}

func runWithContext(ctx context.Context, cfg config.Config, onListen func(addr string)) error {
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

	mailer := email.NewMailerFromConfig(cfg, logger)
	if mailer.IsConfigured() {
		verifyCtx, cancelVerify := context.WithTimeout(ctx, 8*time.Second)
		if err := mailer.Verify(verifyCtx); err != nil {
			logger.Warn("smtp verification failed; email notifications disabled in web UI", "host", cfg.SMTPHost, "port", cfg.SMTPPort, "error", err)
		} else {
			logger.Info("smtp configuration verified", "host", cfg.SMTPHost, "port", cfg.SMTPPort)
		}
		cancelVerify()
	}
	hub := worker.NewHub(worker.HubConfig{Logger: logger})
	manager, err := worker.NewManager(worker.ManagerConfig{
		Store:              dataStore,
		Hub:                hub,
		Notifier:           mailer,
		ScoringBaseURL:     cfg.ScoringBaseURL,
		ScoringInsecureTLS: cfg.ScoringInsecureTLS,
		DataDir:            cfg.DataDir,
		WorkersPerJob:      cfg.ScraperWorkersPerJob,
		MaxGlobalWorkers:   cfg.ScraperMaxGlobalWorkers,
		FinancialsCacheTTL: time.Duration(cfg.CacheFinancialsTTLHours) * time.Hour,
		OwnershipCacheTTL:  time.Duration(cfg.CacheOwnershipTTLHours) * time.Hour,
		Logger:             logger,
	})
	if err != nil {
		return fmt.Errorf("initialize worker manager: %w", err)
	}

	if count, err := manager.RecoverInterrupted(context.Background()); err != nil {
		return fmt.Errorf("mark interrupted jobs on startup: %w", err)
	} else if count > 0 {
		logger.Info("marked interrupted jobs on startup", "count", count)
	}

	sessions, err := crypto.NewSessionManager(cfg.SessionSecret, cfg.IsProduction())
	if err != nil {
		return fmt.Errorf("initialize sessions: %w", err)
	}
	server := &http.Server{
		Addr: fmt.Sprintf(":%d", cfg.Port),
		Handler: web.NewRouter(web.Dependencies{
			Config:   cfg,
			Logger:   logger,
			Store:    dataStore,
			Sessions: sessions,
			Hub:      hub,
			Manager:  manager,
			SMTP:     mailer,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	var cleanupCancel context.CancelFunc
	var cleanupDone <-chan struct{}
	if cfg.RetentionDays > 0 {
		cleanupCtx, cancel := context.WithCancel(context.Background())
		cleanupCancel = cancel
		cleanupDone = dataStore.StartCleanupLoop(cleanupCtx, store.CleanupOptions{
			RetentionDays: cfg.RetentionDays,
			DataDir:       cfg.DataDir,
			Logger:        logger,
		})
	}

	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		if cleanupCancel != nil {
			cleanupCancel()
			<-cleanupDone
		}
		return fmt.Errorf("listen HTTP: %w", err)
	}
	if onListen != nil {
		onListen(listener.Addr().String())
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", listener.Addr().String())
		serveErr <- server.Serve(listener)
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
	hub.Close()
	if err := server.Shutdown(shutdownCtx); err != nil {
		result = errors.Join(result, fmt.Errorf("shutdown HTTP server: %w", err))
	}
	if cleanupCancel != nil {
		cleanupCancel()
		<-cleanupDone
	}
	if err := manager.Shutdown(shutdownCtx); err != nil {
		result = errors.Join(result, fmt.Errorf("shutdown worker manager: %w", err))
	}
	if count, err := dataStore.MarkInterruptedJobs(context.Background()); err != nil {
		result = errors.Join(result, fmt.Errorf("mark interrupted jobs on shutdown: %w", err))
	} else if count > 0 {
		logger.Info("marked interrupted jobs on shutdown", "count", count)
	}
	return result
}
