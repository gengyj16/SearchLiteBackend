package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"searchlite-backend/internal/api"
	"searchlite-backend/internal/config"
	"searchlite-backend/internal/store"
	"searchlite-backend/internal/weather"
)

func main() {
	cfg := config.Load()

	st, err := store.NewSQLite(cfg.DBPath)
	if err != nil {
		log.Fatalf("init store failed: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			log.Printf("close store error: %v", err)
		}
	}()

	weatherSvc := weather.NewService(weather.Options{
		Store: st,
		HTTPClient: &http.Client{
			Timeout: cfg.WeatherUpstreamTimeout,
		},
		CacheTTL:       cfg.WeatherCacheTTL,
		OpenMeteoURL:   cfg.OpenMeteoURL,
		OpenMeteoAQURL: cfg.OpenMeteoAQURL,
		MetNorwayURL:   cfg.MetNorwayURL,
		UserAgent:      cfg.WeatherUserAgent,
	})

	apiServer := api.NewServer(cfg, st, weatherSvc)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("searchlite-backend v%s listening on %s (db=%s, autoApprove=%v, autoDiscover=%v, adminEnabled=%v, passwordProtected=%v)",
			cfg.Version, cfg.Addr, cfg.DBPath, cfg.AutoApprove, cfg.AutoDiscover, cfg.AdminToken != "", cfg.ServerPassword != "")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		log.Fatalf("server error: %v", err)
	case sig := <-sigCh:
		log.Printf("received signal %s, shutting down...", sig)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("graceful shutdown failed: %v", err)
		}
	}
}
