package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jakubtomiczek/godriving/internal/catalog"
	"github.com/jakubtomiczek/godriving/internal/config"
	"github.com/jakubtomiczek/godriving/internal/engine"
	"github.com/jakubtomiczek/godriving/internal/hub"
	"github.com/jakubtomiczek/godriving/internal/notify"
	"github.com/jakubtomiczek/godriving/internal/store"
	"github.com/jakubtomiczek/godriving/internal/web"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cat, err := catalog.Load()
	if err != nil {
		logger.Error("failed to load WORD catalog", "err", err)
		os.Exit(1)
	}
	logger.Info("loaded WORD catalog", "centers", len(cat.Centers), "categories", len(cat.Categories))

	pg, err := store.NewPostgres(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to initialize postgres", "err", err)
		os.Exit(1)
	}
	defer pg.Close()

	rdb, err := store.NewRedis(ctx, cfg.RedisURL)
	if err != nil {
		logger.Error("failed to initialize redis", "err", err)
		os.Exit(1)
	}
	defer rdb.Close()

	wsHub := hub.New(logger)
	notifier := notify.New(logger)
	coordinator := engine.NewCoordinator(pg, rdb, cat, wsHub, cfg, logger)
	dispatcher := engine.NewDispatcher(pg, rdb, cat, wsHub, notifier, cfg, logger)

	var wg sync.WaitGroup

	// Start deduplicated crowdsourced scan scheduler.
	wg.Go(func() {
		coordinator.Run(ctx)
	})

	// Subscribe to Redis Pub/Sub so multi-replica deployments broadcast SSE updates cleanly.
	wg.Go(func() {
		if err := rdb.SubscribeSlotBatches(ctx, func(_ []byte) {
			wsHub.BroadcastSSE("slots_updated", map[string]any{"source": "pubsub"})
		}); err != nil && !errors.Is(err, context.Canceled) {
			logger.Warn("redis pubsub stopped", "err", err)
		}
	})

	srv, err := web.NewServer(cfg, pg, rdb, cat, wsHub, dispatcher, logger)
	if err != nil {
		logger.Error("failed to initialize web server", "err", err)
		os.Exit(1)
	}

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	wg.Go(func() {
		logger.Info("GoDriving server listening", "addr", cfg.Addr, "public_url", cfg.PublicURL)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server error", "err", err)
			stop()
		}
	})

	<-ctx.Done()
	logger.Info("shutting down gracefully...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	wg.Wait()
}
