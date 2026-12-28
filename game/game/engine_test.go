package game

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Hemantabhusal/break-my-cluster/game/attack"
	"github.com/Hemantabhusal/break-my-cluster/game/probe"
)

type testClock struct {
	now time.Time
}

func (c *testClock) Now() time.Time          { return c.now }
func (c *testClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func newTestEngine(clock *testClock) (*Engine, *attack.FakeExecutor) {
	cfg := DefaultConfig("test")
	cfg.FakeMode = true
	cfg.RoundDuration = 5 * time.Minute
	cfg.PlayerCooldown = 5 * time.Second
	cfg.KillPodGlobalCooldown = 3 * time.Second
	exec := attack.NewFakeExecutor(clock.Now, nil)
	eng := NewEngine(cfg, exec, NewMetrics(false), clock.Now)
	return eng, exec
}

func TestRoundStateTransitionsAndTimer(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)}
	eng, _ := newTestEngine(clock)
	ctx := context.Background()

	if snap := eng.Snapshot(); snap.State != StateLobby {
		t.Fatalf("initial state = %s, want lobby", snap.State)
	}

	// Start fragile round.
	snap, err := eng.RoundAction(ctx, "start", attack.TargetFragile)
	if err != nil || snap.State != StateRunning || snap.Target != attack.TargetFragile {
		t.Fatalf("start failed: snap=%+v err=%v", snap, err)
	}

	// Pause after 60s; advancing 120s while paused must not consume round time.
	clock.Advance(60 * time.Second)
	snap, err = eng.RoundAction(ctx, "pause", "")
	if err != nil || snap.State != StatePaused || snap.RemainingSeconds != 240 {
		t.Fatalf("pause failed: state=%s rem=%d err=%v", snap.State, snap.RemainingSeconds, err)
	}
	clock.Advance(120 * time.Second)
	if rem := eng.Snapshot().RemainingSeconds; rem != 240 {
		t.Fatalf("remaining changed while paused: %d, want 240", rem)
	}

	// Resume and let remaining 240s expire -> auto-finishes and saves summary.
	if _, err := eng.RoundAction(ctx, "resume", ""); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	clock.Advance(240 * time.Second)
	eng.Tick()
	snap = eng.Snapshot()
	if snap.State != StateFinished || snap.RemainingSeconds != 0 {
		t.Fatalf("expected finished round with 0s left, got state=%s rem=%d", snap.State, snap.RemainingSeconds)
	}
	if _, ok := snap.Comparisons["fragile"]; !ok {
		t.Fatalf("expected fragile comparison summary saved")
	}
}

func TestCooldownsGlobalLimitsAndOutageScoring(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)}
	eng, _ := newTestEngine(clock)
	ctx := context.Background()

	alice, err := eng.Join("Alice")
	if err != nil {
		t.Fatalf("join Alice: %v", err)
	}
	bob, err := eng.Join("Bob")
	if err != nil {
		t.Fatalf("join Bob: %v", err)
	}

	// Reject attacks in lobby.
	if _, err := eng.RequestAttack(ctx, alice.Token, attack.KindKillPod); !errors.Is(err, ErrRoundNotRunning) {
		t.Fatalf("lobby attack err = %v, want ErrRoundNotRunning", err)
	}

	// Start resilient round (5 pods so repeated kills are valid).
	if _, err := eng.RoundAction(ctx, "start", attack.TargetResilient); err != nil {
		t.Fatalf("start resilient: %v", err)
	}

	// Alice kills a pod -> accepted.
	out, err := eng.RequestAttack(ctx, alice.Token, attack.KindKillPod)
	if err != nil || !out.Accepted {
		t.Fatalf("Alice kill_pod = (%+v, %v), want accepted", out, err)
	}

	// Alice immediate retry -> player cooldown (5s).
	if _, err := eng.RequestAttack(ctx, alice.Token, attack.KindKillPod); !errors.Is(err, ErrPlayerCooldown) {
		t.Fatalf("Alice immediate retry err = %v, want ErrPlayerCooldown", err)
	}

	// Bob after 1s -> class global limit (3s).
	clock.Advance(1 * time.Second)
	if _, err := eng.RequestAttack(ctx, bob.Token, attack.KindKillPod); !errors.Is(err, ErrGlobalLimit) {
		t.Fatalf("Bob at +1s err = %v, want ErrGlobalLimit", err)
	}

	// Bob after 3s total -> accepted!
	clock.Advance(2 * time.Second)
	if out, err := eng.RequestAttack(ctx, bob.Token, attack.KindKillPod); err != nil || !out.Accepted {
		t.Fatalf("Bob at +3s = (%+v, %v), want accepted", out, err)
	}

	// Portal outage at +4s credits both Alice and Bob (within 5s bonus window).
	clock.Advance(1 * time.Second)
	eng.RecordProbe(probe.Sample{At: clock.Now(), Success: false, Status: 503, Duration: 20 * time.Millisecond})

	snap := eng.Snapshot()
	if snap.TotalAttacks != 2 {
		t.Fatalf("TotalAttacks = %d, want 2", snap.TotalAttacks)
	}
	if len(snap.Leaderboard) != 2 || snap.Leaderboard[0].Points != 35 || snap.Leaderboard[1].Points != 35 {
		t.Fatalf("unexpected leaderboard after outage bonus: %+v", snap.Leaderboard)
	}

	// Host removes Bob; Bob's token is immediately rejected.
	if err := eng.RemovePlayer(bob.ID); err != nil {
		t.Fatalf("RemovePlayer: %v", err)
	}
	if _, err := eng.RequestAttack(ctx, bob.Token, attack.KindKillPod); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("removed player err = %v, want ErrUnauthorized", err)
	}
}

func TestNicknameValidationAndUnknownAttackRejected(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)}
	eng, _ := newTestEngine(clock)

	if _, err := eng.Join("   "); !errors.Is(err, ErrInvalidNickname) {
		t.Fatalf("blank nickname err = %v, want ErrInvalidNickname", err)
	}
	if _, err := eng.Join("123456789012345678901"); !errors.Is(err, ErrInvalidNickname) {
		t.Fatalf("21-char nickname err = %v, want ErrInvalidNickname", err)
	}
	p, err := eng.Join("Player1")
	if err != nil {
		t.Fatalf("valid join failed: %v", err)
	}
	if _, err := eng.RequestAttack(context.Background(), p.Token, attack.Kind("rm -rf /")); !errors.Is(err, ErrInvalidAttack) {
		t.Fatalf("unknown attack err = %v, want ErrInvalidAttack", err)
	}
}

func TestTrafficRushAndSlowPodOneAtATimeLimits(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)}
	eng, _ := newTestEngine(clock)
	ctx := context.Background()

	alice, _ := eng.Join("Alice")
	bob, _ := eng.Join("Bob")
	if _, err := eng.RoundAction(ctx, "start", attack.TargetResilient); err != nil {
		t.Fatalf("start resilient: %v", err)
	}

	// Alice starts a 45s traffic rush.
	if out, err := eng.RequestAttack(ctx, alice.Token, attack.KindTrafficRush); err != nil || !out.Accepted {
		t.Fatalf("Alice traffic_rush = (%+v, %v), want accepted", out, err)
	}
	// Bob cannot launch a second overlapping traffic rush at +10s.
	clock.Advance(10 * time.Second)
	if _, err := eng.RequestAttack(ctx, bob.Token, attack.KindTrafficRush); !errors.Is(err, ErrGlobalLimit) {
		t.Fatalf("Bob overlapping traffic_rush err = %v, want ErrGlobalLimit", err)
	}

	// Bob CAN launch a 30s slow_pod while rush is running.
	if out, err := eng.RequestAttack(ctx, bob.Token, attack.KindSlowPod); err != nil || !out.Accepted {
		t.Fatalf("Bob slow_pod = (%+v, %v), want accepted", out, err)
	}
	// Alice cannot launch a second overlapping slow_pod at +15s.
	clock.Advance(5 * time.Second)
	if _, err := eng.RequestAttack(ctx, alice.Token, attack.KindSlowPod); !errors.Is(err, ErrGlobalLimit) {
		t.Fatalf("Alice overlapping slow_pod err = %v, want ErrGlobalLimit", err)
	}

	// Host StopAll clears active rush and slow_pod locks immediately.
	if err := eng.StopAll(ctx); err != nil {
		t.Fatalf("StopAll: %v", err)
	}
	clock.Advance(6 * time.Second)
	if out, err := eng.RequestAttack(ctx, alice.Token, attack.KindTrafficRush); err != nil || !out.Accepted {
		t.Fatalf("Alice traffic_rush after StopAll = (%+v, %v), want accepted", out, err)
	}
}

func TestBadReleaseVoteMajorityTriggersOncePerRound(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)}
	eng, _ := newTestEngine(clock)
	ctx := context.Background()

	p1, _ := eng.Join("P1")
	p2, _ := eng.Join("P2")
	p3, _ := eng.Join("P3")
	if _, err := eng.RoundAction(ctx, "start", attack.TargetResilient); err != nil {
		t.Fatalf("start resilient: %v", err)
	}

	// 3 players -> majority requires 2 votes.
	vs, err := eng.VoteBadRelease(ctx, p1.Token)
	if err != nil || vs.Votes != 1 || vs.Required != 2 || vs.Triggered {
		t.Fatalf("after 1st vote = (%+v, %v), want 1/2 not triggered", vs, err)
	}

	// Duplicate vote by P1 does not trigger.
	vs, err = eng.VoteBadRelease(ctx, p1.Token)
	if err != nil || vs.Votes != 1 || vs.Triggered {
		t.Fatalf("after duplicate vote = (%+v, %v), want 1/2 not triggered", vs, err)
	}

	// Second player reaches majority -> triggers bad release.
	vs, err = eng.VoteBadRelease(ctx, p2.Token)
	if err != nil || !vs.Triggered {
		t.Fatalf("after 2nd vote = (%+v, %v), want triggered", vs, err)
	}

	// Third player cannot trigger a second bad release in the same round.
	if _, err := eng.VoteBadRelease(ctx, p3.Token); !errors.Is(err, ErrVoteAlreadyUsed) {
		t.Fatalf("3rd vote after trigger err = %v, want ErrVoteAlreadyUsed", err)
	}

	// Host revert succeeds.
	if _, err := eng.RevertBadRelease(ctx, attack.TargetResilient); err != nil {
		t.Fatalf("RevertBadRelease err = %v", err)
	}
}
