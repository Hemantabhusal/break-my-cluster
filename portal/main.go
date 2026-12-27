package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

func main() {
	cfg, err := DefaultConfig()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	store := NewGeneratedStore(cfg.DatasetSize)
	metrics := NewMetrics(true)
	srv := NewServer(cfg, store, metrics)

	publicHTTP := &http.Server{
		Addr:              cfg.PublicAddr,
		Handler:           srv.PublicHandler(),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
	}
	faultHTTP := &http.Server{
		Addr:              cfg.FaultAddr,
		Handler:           srv.FaultHandler(),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 2)
	var wg sync.WaitGroup

	startServer := func(name string, s *http.Server) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Printf("portal %s listening on %s (version=%s)", name, s.Addr, cfg.Version)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	startServer("public", publicHTTP)
	startServer("fault", faultHTTP)

	select {
	case <-ctx.Done():
		log.Printf("shutdown signal received")
	case err := <-errCh:
		log.Printf("server error: %v", err)
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := publicHTTP.Shutdown(shutdownCtx); err != nil {
		log.Printf("public server shutdown error: %v", err)
	}
	if err := faultHTTP.Shutdown(shutdownCtx); err != nil {
		log.Printf("fault server shutdown error: %v", err)
	}

	wg.Wait()
}
