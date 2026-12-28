package probe

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Sample represents one synthetic user probe against the portal.
type Sample struct {
	At       time.Time
	Success  bool
	Status   int
	Duration time.Duration
	Err      string
}

// Stats summarizes availability, recovery time and latency for a round.
type Stats struct {
	TotalRequests      int     `json:"total_requests"`
	SuccessfulRequests int     `json:"successful_requests"`
	FailedRequests     int     `json:"failed_requests"`
	AvailabilityPct    float64 `json:"availability_pct"`
	MTTRSeconds        float64 `json:"mttr_seconds"`
	Recoveries         int     `json:"recoveries"`
	InOutage           bool    `json:"in_outage"`
	LastLatencyMS      float64 `json:"last_latency_ms"`
	P95LatencyMS       float64 `json:"p95_latency_ms"`
	LastHealthy        bool    `json:"last_healthy"`
}

// Tracker computes Availability and MTTR using the exact rules in docs/ARCHITECTURE.md:
//   - Any non-200 error or response slower than failureThreshold counts as failed.
//   - Recovery starts at the first failed request and ends at the start of the first
//     continuous recoveryWindow (10s) without a failure.
type Tracker struct {
	mu               sync.Mutex
	failureThreshold time.Duration
	recoveryWindow   time.Duration

	total      int
	successful int
	failed     int

	inOutage           bool
	outageStart        time.Time
	healthyStreakStart time.Time
	recoveries         int
	totalRecoveryTime  time.Duration

	lastHealthy   bool
	lastLatencyMS float64
	latencies     []float64
}

// NewTracker builds a probe statistics tracker.
func NewTracker(failureThreshold, recoveryWindow time.Duration) *Tracker {
	if failureThreshold <= 0 {
		failureThreshold = time.Second
	}
	if recoveryWindow <= 0 {
		recoveryWindow = 10 * time.Second
	}
	return &Tracker{
		failureThreshold: failureThreshold,
		recoveryWindow:   recoveryWindow,
		lastHealthy:      true,
	}
}

// Reset clears all accumulated measurements for a new round.
func (t *Tracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.total = 0
	t.successful = 0
	t.failed = 0
	t.inOutage = false
	t.outageStart = time.Time{}
	t.healthyStreakStart = time.Time{}
	t.recoveries = 0
	t.totalRecoveryTime = 0
	t.lastHealthy = true
	t.lastLatencyMS = 0
	t.latencies = t.latencies[:0]
}

// Record ingests one probe result and reports whether this sample transitioned the portal into an outage.
func (t *Tracker) Record(s Sample) (outageStarted bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	ok := s.Success && s.Duration <= t.failureThreshold
	t.total++
	t.lastLatencyMS = float64(s.Duration.Microseconds()) / 1000.0
	t.latencies = append(t.latencies, t.lastLatencyMS)
	if len(t.latencies) > 100 {
		t.latencies = t.latencies[len(t.latencies)-100:]
	}

	if ok {
		t.successful++
		t.lastHealthy = true
		if t.inOutage {
			if t.healthyStreakStart.IsZero() {
				t.healthyStreakStart = s.At
			} else if s.At.Sub(t.healthyStreakStart) >= t.recoveryWindow {
				// Recovery ended at the start of the continuous 10s failure-free window.
				recoveryDur := t.healthyStreakStart.Sub(t.outageStart)
				if recoveryDur < 0 {
					recoveryDur = 0
				}
				t.totalRecoveryTime += recoveryDur
				t.recoveries++
				t.inOutage = false
				t.outageStart = time.Time{}
				t.healthyStreakStart = time.Time{}
			}
		}
		return false
	}

	t.failed++
	t.lastHealthy = false
	if !t.inOutage {
		t.inOutage = true
		t.outageStart = s.At
		t.healthyStreakStart = time.Time{}
		return true
	}
	// Another failure resets the candidate healthy streak while staying in the same outage.
	t.healthyStreakStart = time.Time{}
	return false
}

// Snapshot returns a consistent copy of the current statistics.
func (t *Tracker) Snapshot() Stats {
	t.mu.Lock()
	defer t.mu.Unlock()

	avail := 100.0
	if t.total > 0 {
		avail = (float64(t.successful) / float64(t.total)) * 100.0
	}
	mttr := 0.0
	if t.recoveries > 0 {
		mttr = (t.totalRecoveryTime.Seconds()) / float64(t.recoveries)
	}

	return Stats{
		TotalRequests:      t.total,
		SuccessfulRequests: t.successful,
		FailedRequests:     t.failed,
		AvailabilityPct:    avail,
		MTTRSeconds:        mttr,
		Recoveries:         t.recoveries,
		InOutage:           t.inOutage,
		LastLatencyMS:      t.lastLatencyMS,
		P95LatencyMS:       percentile95(t.latencies),
		LastHealthy:        t.lastHealthy,
	}
}

func percentile95(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := make([]float64, len(values))
	copy(cp, values)
	sort.Float64s(cp)
	idx := int(float64(len(cp)-1) * 0.95)
	return cp[idx]
}

// HTTPProber sends real synthetic HTTP requests to a portal URL.
type HTTPProber struct {
	client *http.Client
	now    func() time.Time
}

// NewHTTPProber creates an HTTP prober bounded by timeout.
func NewHTTPProber(timeout time.Duration, now func() time.Time) *HTTPProber {
	if now == nil {
		now = time.Now
	}
	return &HTTPProber{
		client: &http.Client{
			Timeout: timeout,
			// Disable keep-alives so kube-proxy balances synthetic probes across all pods and canaries.
			Transport: &http.Transport{
				DisableKeepAlives: true,
			},
		},
		now: now,
	}
}

// Probe performs one GET request to baseURL/result?symbol=790001.
func (p *HTTPProber) Probe(ctx context.Context, baseURL string) Sample {
	start := p.now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/result?symbol=790001", nil)
	if err != nil {
		return Sample{At: start, Success: false, Err: err.Error()}
	}
	resp, err := p.client.Do(req)
	elapsed := p.now().Sub(start)
	if err != nil {
		return Sample{At: start, Success: false, Duration: elapsed, Err: err.Error()}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	ok := resp.StatusCode == http.StatusOK
	errMsg := ""
	if !ok {
		errMsg = fmt.Sprintf("http %d", resp.StatusCode)
	}
	return Sample{
		At:       start,
		Success:  ok,
		Status:   resp.StatusCode,
		Duration: elapsed,
		Err:      errMsg,
	}
}
