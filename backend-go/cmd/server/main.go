package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/api"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/config"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/ratelimit"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/store"
)

func main() {
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st := store.New(store.Options{
		SessionTTL:          cfg.SessionTTL,
		MaxSessions:         cfg.MaxSessions,
		MaxActiveOrders:     cfg.MaxActiveOrders,
		MaxOrdersPerSession: cfg.MaxOrdersPerSession,
	})
	limiter := ratelimit.New(cfg.OrderRateLimitPerMin, cfg.OrderRateBurst, 15*time.Minute)
	temporalClient := api.NewLazyTemporalClient(cfg)
	defer temporalClient.Close()

	srv := api.NewServer(ctx, cfg, st, temporalClient, limiter)

	// Background TTL sweeper for idle sessions and stale rate-limit buckets.
	go func() {
		ticker := time.NewTicker(cfg.SweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if evicted := st.SweepExpired(); evicted > 0 {
					log.Printf("swept %d idle session(s)", evicted)
				}
				limiter.Sweep()
			}
		}
	}()

	publicServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.PublicHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	internalServer := &http.Server{
		Addr:              ":" + cfg.InternalPort,
		Handler:           srv.InternalHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 2)

	go func() {
		log.Printf("Public API + SPA listening on :%s (worker_language=%s, hide_temporal_ui=%v)", cfg.Port, cfg.WorkerLanguage, cfg.HideTemporalUI)
		if err := publicServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	go func() {
		log.Printf("Internal worker API listening on :%s", cfg.InternalPort)
		if err := internalServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		log.Println("Shutting down servers...")
	case err := <-errCh:
		log.Printf("Server error: %v", err)
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = publicServer.Shutdown(shutdownCtx)
	_ = internalServer.Shutdown(shutdownCtx)
}
