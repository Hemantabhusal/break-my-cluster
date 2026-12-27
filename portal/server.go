package main

import (
	"bytes"
	"context"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
)

// Server serves both the public portal endpoints (8080) and the isolated fault endpoint (9000).
type Server struct {
	cfg       Config
	store     *Store
	delay     *DelayController
	metrics   *Metrics
	now       func() time.Time
	sleep     func(ctx context.Context, d time.Duration) error
	randFloat func() float64
}

// NewServer constructs a result portal server with real clock, timer and RNG defaults.
func NewServer(cfg Config, store *Store, metrics *Metrics) *Server {
	delay := NewDelayController(
		time.Now,
		cfg.DefaultDelay,
		cfg.MaxDelay,
		cfg.DefaultFaultDuration,
		cfg.MaxFaultDuration,
	)
	return &Server{
		cfg:       cfg,
		store:     store,
		delay:     delay,
		metrics:   metrics,
		now:       time.Now,
		sleep:     sleepWithContext,
		randFloat: rand.Float64,
	}
}

// PublicHandler serves /, /result, /healthz, /readyz and /metrics on port 8080.
func (s *Server) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.withMetricsAndDelay("/", s.handleSearch))
	mux.HandleFunc("/result", s.withMetricsAndDelay("/result", s.handleResult))
	mux.HandleFunc("/healthz", s.withMetricsAndDelay("/healthz", s.handleHealthz))
	mux.HandleFunc("/readyz", s.withMetricsAndDelay("/readyz", s.handleReadyz))
	// Metrics stays outside the artificial delay so Prometheus scrapes keep working during slow-pod attacks.
	mux.Handle("/metrics", s.metrics.Handler())
	return mux
}

// FaultHandler serves /fault/delay on port 9000.
func (s *Server) FaultHandler() http.Handler {
	return s.delay.Handler()
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (s *Server) withMetricsAndDelay(route string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := s.now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		// Delay applies to /, /result, /healthz and /readyz so Kubernetes probes detect a slow pod.
		if d, _ := s.delay.Current(); d > 0 {
			if err := s.sleep(r.Context(), d); err != nil {
				if isContextDone(err) {
					rec.WriteHeader(http.StatusServiceUnavailable)
					s.metrics.Observe(route, rec.status, s.now().Sub(start))
					return
				}
			}
		}

		next(rec, r)
		s.metrics.Observe(route, rec.status, s.now().Sub(start))
	}
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.renderSearch(w, http.StatusOK, "")
}

func (s *Server) handleResult(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Faulty release fails only on /result so health probes still pass and the canary catches it.
	if s.cfg.ErrorRate > 0 && s.randFloat() < s.cfg.ErrorRate {
		http.Error(w, "internal server error: result lookup failed", http.StatusInternalServerError)
		return
	}

	symbol := strings.TrimSpace(r.URL.Query().Get("symbol"))
	if symbol == "" {
		s.renderSearch(w, http.StatusBadRequest, "Please enter a symbol number.")
		return
	}

	res, ok := s.store.Lookup(symbol)
	if !ok {
		s.renderSearch(w, http.StatusNotFound, "No exam result found for symbol "+symbol+".")
		return
	}

	var buf bytes.Buffer
	if err := resultTmpl.Execute(&buf, resultPageData{
		Result:  res,
		Version: s.cfg.Version,
	}); err != nil {
		http.Error(w, "failed to render result", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) renderSearch(w http.ResponseWriter, status int, errMsg string) {
	var buf bytes.Buffer
	if err := searchTmpl.Execute(&buf, searchPageData{
		Samples: s.store.Samples(),
		Version: s.cfg.Version,
		Error:   errMsg,
	}); err != nil {
		http.Error(w, "failed to render page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ready\n"))
}
