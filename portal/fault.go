package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

// DelayController stores an auto-expiring artificial delay for the slow-pod attack.
type DelayController struct {
	mu              sync.RWMutex
	delay           time.Duration
	expiresAt       time.Time
	now             func() time.Time
	defaultDelay    time.Duration
	maxDelay        time.Duration
	defaultDuration time.Duration
	maxDuration     time.Duration
}

// NewDelayController creates a controller bounded by the supplied limits.
func NewDelayController(now func() time.Time, defaultDelay, maxDelay, defaultDuration, maxDuration time.Duration) *DelayController {
	if now == nil {
		now = time.Now
	}
	return &DelayController{
		now:             now,
		defaultDelay:    defaultDelay,
		maxDelay:        maxDelay,
		defaultDuration: defaultDuration,
		maxDuration:     maxDuration,
	}
}

// Set activates a delay for duration, clamping to configured upper bounds.
// A zero delay or duration clears any active delay.
func (c *DelayController) Set(delay, duration time.Duration) (time.Duration, time.Duration) {
	if delay <= 0 || duration <= 0 {
		c.Clear()
		return 0, 0
	}
	if delay > c.maxDelay {
		delay = c.maxDelay
	}
	if duration > c.maxDuration {
		duration = c.maxDuration
	}

	c.mu.Lock()
	c.delay = delay
	c.expiresAt = c.now().Add(duration)
	c.mu.Unlock()
	return delay, duration
}

// Clear removes any active delay immediately.
func (c *DelayController) Clear() {
	c.mu.Lock()
	c.delay = 0
	c.expiresAt = time.Time{}
	c.mu.Unlock()
}

// Current returns the active delay and remaining lifetime, or zeroes if inactive/expired.
func (c *DelayController) Current() (time.Duration, time.Duration) {
	c.mu.RLock()
	delay := c.delay
	expiresAt := c.expiresAt
	c.mu.RUnlock()

	if delay <= 0 || expiresAt.IsZero() {
		return 0, 0
	}
	remaining := expiresAt.Sub(c.now())
	if remaining <= 0 {
		return 0, 0
	}
	return delay, remaining
}

type delayRequest struct {
	DelayMS   *int `json:"delay_ms"`
	DurationS *int `json:"duration_s"`
}

type delayResponse struct {
	Active     bool  `json:"active"`
	DelayMS    int64 `json:"delay_ms"`
	RemainingS int64 `json:"remaining_s"`
}

// Handler returns the HTTP handler for the isolated fault port (9000).
func (c *DelayController) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/fault/delay", c.handleDelay)
	return mux
}

func (c *DelayController) handleDelay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodGet:
		c.writeStatus(w)
	case http.MethodDelete:
		c.Clear()
		c.writeStatus(w)
	case http.MethodPost:
		var req delayRequest
		body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil {
			http.Error(w, `{"error":"failed to read body"}`, http.StatusBadRequest)
			return
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, `{"error":"invalid json"}`, http.StatusBadRequest)
				return
			}
		}

		delay := c.defaultDelay
		if req.DelayMS != nil {
			if *req.DelayMS < 0 {
				http.Error(w, `{"error":"delay_ms must be >= 0"}`, http.StatusBadRequest)
				return
			}
			delay = time.Duration(*req.DelayMS) * time.Millisecond
		}

		duration := c.defaultDuration
		if req.DurationS != nil {
			if *req.DurationS < 0 {
				http.Error(w, `{"error":"duration_s must be >= 0"}`, http.StatusBadRequest)
				return
			}
			duration = time.Duration(*req.DurationS) * time.Second
		}

		c.Set(delay, duration)
		c.writeStatus(w)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	}
}

func (c *DelayController) writeStatus(w http.ResponseWriter) {
	delay, remaining := c.Current()
	resp := delayResponse{
		Active:     delay > 0,
		DelayMS:    delay.Milliseconds(),
		RemainingS: int64(remaining.Seconds()),
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func isContextDone(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
