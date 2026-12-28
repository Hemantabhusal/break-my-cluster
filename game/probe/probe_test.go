package probe

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTrackerAvailabilityAndSlowFailureRule(t *testing.T) {
	tr := NewTracker(time.Second, 10*time.Second)
	base := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)

	tr.Record(Sample{At: base, Success: true, Duration: 20 * time.Millisecond})
	tr.Record(Sample{At: base.Add(200 * time.Millisecond), Success: true, Duration: 999 * time.Millisecond})
	// Slower than 1s counts as failed even with HTTP 200.
	outage := tr.Record(Sample{At: base.Add(400 * time.Millisecond), Success: true, Duration: 1200 * time.Millisecond})
	if !outage {
		t.Fatal("expected outage to start on slow request > 1s")
	}
	tr.Record(Sample{At: base.Add(600 * time.Millisecond), Success: false, Status: 500, Duration: 10 * time.Millisecond})

	stats := tr.Snapshot()
	if stats.TotalRequests != 4 || stats.SuccessfulRequests != 2 || stats.FailedRequests != 2 {
		t.Fatalf("unexpected counts: %+v", stats)
	}
	if math.Abs(stats.AvailabilityPct-50.0) > 0.01 {
		t.Fatalf("AvailabilityPct = %.2f, want 50.00", stats.AvailabilityPct)
	}
	if !stats.InOutage {
		t.Fatal("expected InOutage = true")
	}
}

func TestTrackerMTTRUsesStartOfTenSecondCleanWindow(t *testing.T) {
	tr := NewTracker(time.Second, 10*time.Second)
	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)

	// Outage 1: fails at t=0s and t=5s, then succeeds continuously from t=6s onward.
	// At t=16s (10s clean streak), recovery is recorded as (6s - 0s) = 6s.
	tr.Record(Sample{At: t0, Success: false, Duration: 10 * time.Millisecond})
	tr.Record(Sample{At: t0.Add(5 * time.Second), Success: false, Duration: 10 * time.Millisecond})
	tr.Record(Sample{At: t0.Add(6 * time.Second), Success: true, Duration: 10 * time.Millisecond})
	tr.Record(Sample{At: t0.Add(15 * time.Second), Success: true, Duration: 10 * time.Millisecond})

	if s := tr.Snapshot(); !s.InOutage || s.Recoveries != 0 {
		t.Fatalf("recovered too early at 9s clean streak: %+v", s)
	}

	tr.Record(Sample{At: t0.Add(16 * time.Second), Success: true, Duration: 10 * time.Millisecond})
	s := tr.Snapshot()
	if s.InOutage || s.Recoveries != 1 {
		t.Fatalf("expected 1 recovery at 10s clean streak, got %+v", s)
	}
	if math.Abs(s.MTTRSeconds-6.0) > 0.01 {
		t.Fatalf("MTTRSeconds = %.2f, want 6.00", s.MTTRSeconds)
	}

	// Outage 2: fails at t=30s, interrupted clean streak at t=32s..35s, fails at t=36s,
	// recovers starting at t=40s, confirmed at t=50s -> recovery = 10s; MTTR = (6 + 10)/2 = 8s.
	tr.Record(Sample{At: t0.Add(30 * time.Second), Success: false, Duration: 10 * time.Millisecond})
	tr.Record(Sample{At: t0.Add(32 * time.Second), Success: true, Duration: 10 * time.Millisecond})
	tr.Record(Sample{At: t0.Add(36 * time.Second), Success: false, Duration: 10 * time.Millisecond})
	tr.Record(Sample{At: t0.Add(40 * time.Second), Success: true, Duration: 10 * time.Millisecond})
	tr.Record(Sample{At: t0.Add(50 * time.Second), Success: true, Duration: 10 * time.Millisecond})

	s = tr.Snapshot()
	if s.Recoveries != 2 || math.Abs(s.MTTRSeconds-8.0) > 0.01 {
		t.Fatalf("after 2nd outage got recoveries=%d MTTR=%.2f, want 2 and 8.00", s.Recoveries, s.MTTRSeconds)
	}
}

func TestHTTPProber(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/result" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()

	p := NewHTTPProber(time.Second, nil)
	okSample := p.Probe(context.Background(), srv.URL)
	if !okSample.Success || okSample.Status != http.StatusOK {
		t.Fatalf("expected success sample, got %+v", okSample)
	}

	status = http.StatusInternalServerError
	failSample := p.Probe(context.Background(), srv.URL)
	if failSample.Success || failSample.Status != http.StatusInternalServerError {
		t.Fatalf("expected failed 500 sample, got %+v", failSample)
	}
}
