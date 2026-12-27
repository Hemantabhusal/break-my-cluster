package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestServer(t *testing.T, errorRate float64, clock *fakeClock) (*Server, *[]time.Duration) {
	t.Helper()
	cfg := Config{
		Version:              "test-sha",
		ErrorRate:            errorRate,
		DatasetSize:          150,
		DefaultDelay:         3 * time.Second,
		MaxDelay:             10 * time.Second,
		DefaultFaultDuration: 30 * time.Second,
		MaxFaultDuration:     60 * time.Second,
	}
	store := NewGeneratedStore(cfg.DatasetSize)
	metrics := NewMetrics(false)
	srv := NewServer(cfg, store, metrics)
	srv.now = clock.Now
	srv.delay = NewDelayController(
		clock.Now,
		cfg.DefaultDelay,
		cfg.MaxDelay,
		cfg.DefaultFaultDuration,
		cfg.MaxFaultDuration,
	)

	var slept []time.Duration
	srv.sleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		clock.Advance(d)
		return nil
	}
	return srv, &slept
}

func TestSearchAndResultLookup(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	srv, _ := newTestServer(t, 0, clock)
	pub := srv.PublicHandler()

	// Search page
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	pub.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "790001") {
		t.Fatalf("GET / missing sample symbol 790001")
	}

	// Valid result
	req = httptest.NewRequest(http.MethodGet, "/result?symbol=790001", nil)
	rec = httptest.NewRecorder()
	pub.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /result valid status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Candidate 0001") {
		t.Fatalf("GET /result missing candidate name")
	}

	// Missing symbol
	req = httptest.NewRequest(http.MethodGet, "/result", nil)
	rec = httptest.NewRecorder()
	pub.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /result empty status = %d, want 400", rec.Code)
	}

	// Unknown symbol + HTML escaping
	req = httptest.NewRequest(http.MethodGet, "/result?symbol=%3Cscript%3Ex%3C/script%3E", nil)
	rec = httptest.NewRecorder()
	pub.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /result unknown status = %d, want 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<script>") {
		t.Fatalf("GET /result did not escape symbol in error message")
	}

	// Unknown route
	req = httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
	rec = httptest.NewRecorder()
	pub.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /does-not-exist status = %d, want 404", rec.Code)
	}
}

func TestFaultyReleaseOnlyFailsResultPage(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	srv, _ := newTestServer(t, 0.5, clock)
	pub := srv.PublicHandler()

	// Alternate below and above 0.5 to verify deterministic 50% failure on /result.
	draws := []float64{0.1, 0.9, 0.2, 0.8}
	idx := 0
	srv.randFloat = func() float64 {
		v := draws[idx%len(draws)]
		idx++
		return v
	}

	var failures, successes int
	for range len(draws) {
		req := httptest.NewRequest(http.MethodGet, "/result?symbol=790001", nil)
		rec := httptest.NewRecorder()
		pub.ServeHTTP(rec, req)
		switch rec.Code {
		case http.StatusInternalServerError:
			failures++
		case http.StatusOK:
			successes++
		default:
			t.Fatalf("unexpected /result status %d", rec.Code)
		}
	}
	if failures != 2 || successes != 2 {
		t.Fatalf("got %d failures and %d successes, want 2 and 2", failures, successes)
	}

	// Even with 100% error rate, probes and search page must still pass.
	srvAllFail, _ := newTestServer(t, 1.0, clock)
	pubAllFail := srvAllFail.PublicHandler()
	for _, path := range []string{"/", "/healthz", "/readyz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		pubAllFail.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s with ErrorRate=1.0 got status %d, want 200", path, rec.Code)
		}
	}
}

func TestSlowPodDelayAppliesToProbesAndExpires(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	srv, slept := newTestServer(t, 0, clock)
	pub := srv.PublicHandler()
	fault := srv.FaultHandler()

	// Activate 3s delay for 30s via fault port.
	req := httptest.NewRequest(http.MethodPost, "/fault/delay", strings.NewReader(`{"delay_ms":3000,"duration_s":30}`))
	rec := httptest.NewRecorder()
	fault.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /fault/delay status = %d, want 200", rec.Code)
	}
	var status delayResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("unmarshal delayResponse: %v", err)
	}
	if !status.Active || status.DelayMS != 3000 {
		t.Fatalf("unexpected delayResponse: %+v", status)
	}

	// All four routes including /healthz and /readyz must be delayed.
	for _, path := range []string{"/", "/result?symbol=790001", "/healthz", "/readyz"} {
		rec = httptest.NewRecorder()
		pub.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
	}
	if len(*slept) != 4 {
		t.Fatalf("slept %d times, want 4", len(*slept))
	}
	for i, d := range *slept {
		if d != 3*time.Second {
			t.Fatalf("sleep[%d] = %v, want 3s", i, d)
		}
	}

	// /metrics must NOT be delayed so Prometheus scrapes keep working.
	rec = httptest.NewRecorder()
	pub.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", rec.Code)
	}
	if len(*slept) != 4 {
		t.Fatalf("/metrics unexpectedly slept (total sleeps = %d)", len(*slept))
	}

	// Advance clock past expiration; requests should no longer sleep.
	clock.Advance(31 * time.Second)
	rec = httptest.NewRecorder()
	pub.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if len(*slept) != 4 {
		t.Fatalf("delay did not expire after duration (total sleeps = %d)", len(*slept))
	}
}

func TestDelayClearAndValidation(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	srv, slept := newTestServer(t, 0, clock)
	pub := srv.PublicHandler()
	fault := srv.FaultHandler()

	// Clamp above max values (maxDelay=10s, maxDuration=60s).
	rec := httptest.NewRecorder()
	fault.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/fault/delay", strings.NewReader(`{"delay_ms":99999,"duration_s":999}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("clamped POST status = %d, want 200", rec.Code)
	}
	var status delayResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &status)
	if status.DelayMS != 10000 || status.RemainingS != 60 {
		t.Fatalf("expected clamped delay=10000ms remaining=60s, got %+v", status)
	}

	// Clear via DELETE.
	rec = httptest.NewRecorder()
	fault.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/fault/delay", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /fault/delay status = %d, want 200", rec.Code)
	}
	pub.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if len(*slept) != 0 {
		t.Fatalf("expected no sleep after DELETE, got %d", len(*slept))
	}

	// Reject invalid JSON and negative values.
	for _, body := range []string{`{bad`, `{"delay_ms":-1}`, `{"duration_s":-5}`} {
		rec = httptest.NewRecorder()
		fault.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/fault/delay", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST %s status = %d, want 400", body, rec.Code)
		}
	}
}

func TestSleepWithContextCancelsEarly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := sleepWithContext(ctx, time.Minute)
	if err == nil {
		t.Fatal("expected context error, got nil")
	}
}

func TestPrometheusMetricsRecorded(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	srv, _ := newTestServer(t, 0, clock)
	pub := srv.PublicHandler()

	pub.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/result?symbol=790001", nil))
	pub.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/result?symbol=999999", nil))

	rec := httptest.NewRecorder()
	pub.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()

	for _, want := range []string{
		`http_requests_total{code="200",route="/result"} 1`,
		`http_requests_total{code="404",route="/result"} 1`,
		`http_request_duration_seconds_count{route="/result"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics output missing %q", want)
		}
	}
}
