package attack

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// FakeExecutor simulates attacks in memory so rules, scoring and UI can be tested without a cluster.
type FakeExecutor struct {
	mu               sync.Mutex
	now              func() time.Time
	fragileDownUntil time.Time
	resilientDropEnd time.Time
	rushTarget       Target
	rushStart        time.Time
	rushUntil        time.Time
	slowTarget       Target
	slowStart        time.Time
	slowUntil        time.Time
	badTarget        Target
	badStart         time.Time
	badActive        bool
	badSampleCounter int
	onKill           func(target Target)
}

// NewFakeExecutor builds a fake executor with an injectable clock.
func NewFakeExecutor(now func() time.Time, onKill func(target Target)) *FakeExecutor {
	if now == nil {
		now = time.Now
	}
	return &FakeExecutor{
		now:    now,
		onKill: onKill,
	}
}

// Execute simulates kill_pod, traffic_rush and slow_pod attacks in memory.
func (f *FakeExecutor) Execute(ctx context.Context, target Target, kind Kind) (Result, error) {
	if _, err := NamespaceFor(target); err != nil {
		return Result{}, err
	}
	if !ValidKind(kind) {
		return Result{}, fmt.Errorf("unknown attack %q", kind)
	}

	f.mu.Lock()
	now := f.now()
	switch kind {
	case KindKillPod:
		if target == TargetFragile {
			if now.Before(f.fragileDownUntil) {
				f.mu.Unlock()
				return Result{}, ErrNoReadyPods
			}
			f.fragileDownUntil = now.Add(6 * time.Second)
		} else {
			f.resilientDropEnd = now.Add(3 * time.Second)
		}
		f.mu.Unlock()
		if f.onKill != nil {
			f.onKill(target)
		}
		return Result{Summary: fmt.Sprintf("Deleted simulated %s portal pod", target)}, nil

	case KindTrafficRush:
		f.rushTarget = target
		f.rushStart = now
		f.rushUntil = now.Add(45 * time.Second)
		f.mu.Unlock()
		return Result{Summary: fmt.Sprintf("Started simulated 45s traffic rush on %s portal", target)}, nil

	case KindSlowPod:
		f.slowTarget = target
		f.slowStart = now
		f.slowUntil = now.Add(30 * time.Second)
		f.mu.Unlock()
		return Result{Summary: fmt.Sprintf("Injected simulated 3000ms delay into one %s pod for 30s", target)}, nil

	case KindBadRelease:
		f.badTarget = target
		f.badStart = now
		f.badActive = true
		f.badSampleCounter = 0
		f.mu.Unlock()
		return Result{Summary: fmt.Sprintf("Simulated bad release committed to %s overlay", target)}, nil
	default:
		f.mu.Unlock()
		return Result{}, fmt.Errorf("unknown attack %q", kind)
	}
}

// RevertBadRelease clears any simulated bad release.
func (f *FakeExecutor) RevertBadRelease(ctx context.Context, target Target) (Result, error) {
	if _, err := NamespaceFor(target); err != nil {
		return Result{}, err
	}
	f.mu.Lock()
	if f.badTarget == target {
		f.badActive = false
	}
	f.mu.Unlock()
	return Result{Summary: fmt.Sprintf("Reverted simulated bad release on %s overlay", target)}, nil
}

// StopAll clears all simulated fault states.
func (f *FakeExecutor) StopAll(ctx context.Context) error {
	f.mu.Lock()
	f.fragileDownUntil = time.Time{}
	f.resilientDropEnd = time.Time{}
	f.rushUntil = time.Time{}
	f.slowUntil = time.Time{}
	f.badActive = false
	f.mu.Unlock()
	return nil
}

// ReadyPods returns the simulated count of ready pods for target.
func (f *FakeExecutor) ReadyPods(ctx context.Context, target Target) (int, error) {
	if _, err := NamespaceFor(target); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()

	if target == TargetFragile {
		if now.Before(f.fragileDownUntil) {
			return 0, nil
		}
		return 1, nil
	}

	pods := 5
	// Simulated HPA scales resilient up to 8 pods shortly after a traffic rush starts.
	if f.rushTarget == TargetResilient && now.Before(f.rushUntil) && now.Sub(f.rushStart) >= 5*time.Second {
		pods = 8
	}
	if now.Before(f.resilientDropEnd) {
		pods--
	}
	// Simulated readiness probe isolates a slow pod between t+3s and t+12s until restart completes.
	if f.slowTarget == TargetResilient && now.Before(f.slowUntil) {
		elapsed := now.Sub(f.slowStart)
		if elapsed >= 3*time.Second && elapsed < 12*time.Second {
			pods--
		}
	}
	return pods, nil
}

// SimulatedProbeStatus returns synthetic latency and failure state for fake-mode probing.
func (f *FakeExecutor) SimulatedProbeStatus(target Target) (healthy bool, latency time.Duration, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()

	if target == TargetFragile {
		if now.Before(f.fragileDownUntil) {
			return false, 18 * time.Millisecond, "simulated pod crash"
		}
		if f.slowTarget == TargetFragile && now.Before(f.slowUntil) {
			return false, 3015 * time.Millisecond, "simulated 3s slow pod delay"
		}
		if f.rushTarget == TargetFragile && now.Before(f.rushUntil) {
			return false, 1350 * time.Millisecond, "simulated fragile pod overload"
		}
		if f.badActive && f.badTarget == TargetFragile {
			f.badSampleCounter++
			if f.badSampleCounter%2 == 1 {
				return false, 15 * time.Millisecond, "simulated faulty release HTTP 500"
			}
		}
		return true, 12 * time.Millisecond, ""
	}

	// Resilient canary exposes ~20% of traffic (50% error -> ~10% total errors) for 15s, then rolls back.
	if f.badActive && f.badTarget == TargetResilient {
		if now.Sub(f.badStart) < 15*time.Second {
			f.badSampleCounter++
			if f.badSampleCounter%10 == 1 {
				return false, 15 * time.Millisecond, "simulated canary HTTP 500"
			}
		} else {
			f.badActive = false
		}
	}

	// Resilient experiences a brief latency bump during rush until HPA scales out.
	if f.rushTarget == TargetResilient && now.Before(f.rushUntil) {
		if now.Sub(f.rushStart) < 5*time.Second {
			return true, 420 * time.Millisecond, ""
		}
		return true, 45 * time.Millisecond, ""
	}
	if f.slowTarget == TargetResilient && now.Before(f.slowUntil) && now.Sub(f.slowStart) < 4*time.Second {
		return true, 180 * time.Millisecond, ""
	}
	return true, 12 * time.Millisecond, ""
}

// IsFragileDown reports whether the simulated fragile pod is currently restarting.
func (f *FakeExecutor) IsFragileDown() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now().Before(f.fragileDownUntil)
}
