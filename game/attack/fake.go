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

// Execute simulates an attack and optionally notifies the fake prober hook.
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
	case KindTrafficRush, KindSlowPod, KindBadRelease:
		f.mu.Unlock()
		return Result{}, ErrNotImplemented
	default:
		f.mu.Unlock()
		return Result{}, fmt.Errorf("unknown attack %q", kind)
	}
}

// StopAll clears all simulated fault states.
func (f *FakeExecutor) StopAll(ctx context.Context) error {
	f.mu.Lock()
	f.fragileDownUntil = time.Time{}
	f.resilientDropEnd = time.Time{}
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
	if now.Before(f.resilientDropEnd) {
		return 4, nil
	}
	return 5, nil
}

// IsFragileDown reports whether the simulated fragile pod is currently restarting.
func (f *FakeExecutor) IsFragileDown() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now().Before(f.fragileDownUntil)
}
