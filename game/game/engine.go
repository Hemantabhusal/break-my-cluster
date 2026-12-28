package game

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Hemantabhusal/break-my-cluster/game/attack"
	"github.com/Hemantabhusal/break-my-cluster/game/probe"
	"github.com/Hemantabhusal/break-my-cluster/game/score"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"net/http"
)

// RoundState follows the state machine in docs/ARCHITECTURE.md.
type RoundState string

const (
	StateLobby    RoundState = "lobby"
	StateRunning  RoundState = "running"
	StatePaused   RoundState = "paused"
	StateFinished RoundState = "finished"
)

// Rule errors mapped to HTTP status codes by the web layer.
var (
	ErrInvalidNickname = errors.New("nickname must be 1 to 20 characters")
	ErrUnauthorized    = errors.New("invalid or expired player session")
	ErrRoundNotRunning = errors.New("attacks are only allowed while a round is running")
	ErrPlayerCooldown  = errors.New("player cooldown active")
	ErrGlobalLimit     = errors.New("class attack limit active")
	ErrInvalidAction   = errors.New("invalid round transition")
	ErrInvalidAttack   = errors.New("unknown attack")
	ErrPlayerNotFound  = errors.New("player not found")
	ErrVoteAlreadyUsed = errors.New("bad release already triggered this round")
)

// Player holds one joined participant's session and cooldown tracking.
type Player struct {
	ID         string
	Nickname   string
	Token      string
	LastAttack time.Time
	JoinedAt   time.Time
}

// FeedEvent records a live event shown on the scoreboard.
type FeedEvent struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	Type     string    `json:"type"`
	Player   string    `json:"player,omitempty"`
	Attack   string    `json:"attack,omitempty"`
	Message  string    `json:"message"`
	Target   string    `json:"target"`
	Accepted bool      `json:"accepted"`
}

// VoteStatus tracks class votes for the bad-release attack.
type VoteStatus struct {
	Votes     int  `json:"votes"`
	Required  int  `json:"required"`
	Triggered bool `json:"triggered"`
}

// Snapshot is the complete live game state pushed over WebSocket to phones and scoreboard.
type Snapshot struct {
	State              RoundState                    `json:"state"`
	Target             attack.Target                 `json:"target"`
	RemainingSeconds   int                           `json:"remaining_seconds"`
	RoundLengthSeconds int                           `json:"round_length_seconds"`
	ReadyPods          int                           `json:"ready_pods"`
	PlayerCount        int                           `json:"player_count"`
	TotalAttacks       int                           `json:"total_attacks"`
	Stats              probe.Stats                   `json:"stats"`
	ClusterScore       float64                       `json:"cluster_score"`
	Leaderboard        []score.PlayerEntry           `json:"leaderboard"`
	Events             []FeedEvent                   `json:"events"`
	Comparisons        map[string]score.RoundSummary `json:"comparisons"`
	Vote               VoteStatus                    `json:"vote"`
	FakeMode           bool                          `json:"fake_mode"`
	PublicJoinURL      string                        `json:"public_join_url,omitempty"`
	EnabledAttacks     []attack.Kind                 `json:"enabled_attacks"`
}

// Metrics exposes game-level Prometheus counters and gauges.
type Metrics struct {
	registry        *prometheus.Registry
	attacksLaunched *prometheus.CounterVec
	attacksRejected *prometheus.CounterVec
	availability    prometheus.Gauge
	mttrSeconds     prometheus.Gauge
	readyPods       prometheus.Gauge
}

// NewMetrics constructs the game server Prometheus registry.
func NewMetrics(includeProcess bool) *Metrics {
	reg := prometheus.NewRegistry()
	if includeProcess {
		reg.MustRegister(
			collectors.NewGoCollector(),
			collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		)
	}
	launched := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "game_attacks_launched_total",
		Help: "Total attacks accepted and executed by the game server.",
	}, []string{"target", "attack"})
	rejected := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "game_attacks_rejected_total",
		Help: "Total player attack requests rejected by game rules.",
	}, []string{"reason"})
	avail := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "game_portal_availability_percent",
		Help: "Measured portal availability percentage for the active round.",
	})
	mttr := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "game_portal_mttr_seconds",
		Help: "Measured mean time to recovery in seconds for the active round.",
	})
	pods := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "game_portal_ready_pods",
		Help: "Number of ready portal pods in the active target namespace.",
	})
	reg.MustRegister(launched, rejected, avail, mttr, pods)
	return &Metrics{
		registry:        reg,
		attacksLaunched: launched,
		attacksRejected: rejected,
		availability:    avail,
		mttrSeconds:     mttr,
		readyPods:       pods,
	}
}

// Handler serves /metrics for Prometheus.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Engine coordinates rounds, players, rules, attacks, probes, scoring and live updates.
type Engine struct {
	cfg      Config
	executor attack.Executor
	tracker  *probe.Tracker
	board    *score.Board
	metrics  *Metrics
	now      func() time.Time

	mu              sync.Mutex
	state           RoundState
	target          attack.Target
	remaining       time.Duration
	lastTickAt      time.Time
	readyPods       int
	totalAttacks    int
	lastKillAt      time.Time
	rushActiveUntil time.Time
	slowActiveUntil time.Time
	badReleaseVoted map[string]bool
	badReleaseUsed  bool

	playersByID    map[string]*Player
	playersByToken map[string]*Player
	nextEventID    int64
	events         []FeedEvent

	subMu       sync.Mutex
	subscribers map[chan Snapshot]struct{}
}

// NewEngine wires together the game rules, executor, probe tracker and score board.
func NewEngine(cfg Config, executor attack.Executor, metrics *Metrics, now func() time.Time) *Engine {
	if now == nil {
		now = time.Now
	}
	if metrics == nil {
		metrics = NewMetrics(false)
	}
	return &Engine{
		cfg:             cfg,
		executor:        executor,
		tracker:         probe.NewTracker(cfg.ProbeTimeout, cfg.RecoveryWindow),
		board:           score.NewBoard(cfg.OutageBonusWindow),
		metrics:         metrics,
		now:             now,
		state:           StateLobby,
		target:          attack.TargetFragile,
		remaining:       cfg.RoundDuration,
		readyPods:       1,
		badReleaseVoted: make(map[string]bool),
		playersByID:     make(map[string]*Player),
		playersByToken:  make(map[string]*Player),
		subscribers:     make(map[chan Snapshot]struct{}),
	}
}

// Config returns the active game configuration.
func (e *Engine) Config() Config {
	return e.cfg
}

// MetricsHandler returns the Prometheus HTTP handler.
func (e *Engine) MetricsHandler() http.Handler {
	return e.metrics.Handler()
}

// Subscribe registers a channel that receives live Snapshot broadcasts.
func (e *Engine) Subscribe() (chan Snapshot, func()) {
	ch := make(chan Snapshot, 8)
	e.subMu.Lock()
	e.subscribers[ch] = struct{}{}
	e.subMu.Unlock()

	cancel := func() {
		e.subMu.Lock()
		delete(e.subscribers, ch)
		e.subMu.Unlock()
	}
	return ch, cancel
}

func (e *Engine) broadcast(snap Snapshot) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	for ch := range e.subscribers {
		select {
		case ch <- snap:
		default:
			// Drop oldest stale snapshot so slow clients never block the engine.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- snap:
			default:
			}
		}
	}
}

// Join registers a player with a sanitized nickname and returns a random session token.
func (e *Engine) Join(rawNickname string) (Player, error) {
	nick := strings.TrimSpace(rawNickname)
	nickLen := utf8.RuneCountInString(nick)
	if nickLen == 0 || nickLen > 20 {
		return Player{}, ErrInvalidNickname
	}

	p := &Player{
		ID:       randomHex(8),
		Nickname: nick,
		Token:    randomHex(16),
		JoinedAt: e.now(),
	}

	e.mu.Lock()
	e.playersByID[p.ID] = p
	e.playersByToken[p.Token] = p
	e.board.EnsurePlayer(p.ID, p.Nickname)
	e.appendEventLocked(FeedEvent{
		Type:     "join",
		Player:   p.Nickname,
		Message:  fmt.Sprintf("%s joined the game", p.Nickname),
		Target:   string(e.target),
		Accepted: true,
	})
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.broadcast(snap)
	return *p, nil
}

// RemovePlayer kicks a player by ID (host action).
func (e *Engine) RemovePlayer(playerID string) error {
	e.mu.Lock()
	p, ok := e.playersByID[playerID]
	if !ok {
		e.mu.Unlock()
		return ErrPlayerNotFound
	}
	delete(e.playersByID, p.ID)
	delete(e.playersByToken, p.Token)
	delete(e.badReleaseVoted, p.ID)
	e.board.RemovePlayer(p.ID)
	e.appendEventLocked(FeedEvent{
		Type:     "host",
		Player:   p.Nickname,
		Message:  fmt.Sprintf("Host removed %s", p.Nickname),
		Target:   string(e.target),
		Accepted: true,
	})
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.broadcast(snap)
	return nil
}

// RoundAction executes a host round state transition: start, pause, resume, end, or reset.
func (e *Engine) RoundAction(ctx context.Context, action string, target attack.Target) (Snapshot, error) {
	e.mu.Lock()
	now := e.now()
	e.advanceClockLocked(now)

	switch action {
	case "start":
		if e.state != StateLobby && e.state != StateFinished {
			e.mu.Unlock()
			return Snapshot{}, ErrInvalidAction
		}
		if target == "" {
			target = e.target
		}
		if !attack.ValidTarget(target) {
			e.mu.Unlock()
			return Snapshot{}, ErrInvalidAction
		}
		e.target = target
		e.state = StateRunning
		e.remaining = e.cfg.RoundDuration
		e.lastTickAt = now
		e.totalAttacks = 0
		e.lastKillAt = time.Time{}
		e.rushActiveUntil = time.Time{}
		e.slowActiveUntil = time.Time{}
		e.badReleaseVoted = make(map[string]bool)
		e.badReleaseUsed = false
		for _, p := range e.playersByID {
			p.LastAttack = time.Time{}
		}
		e.tracker.Reset()
		e.board.ResetRoundScores()
		e.appendEventLocked(FeedEvent{
			Type:     "round",
			Message:  fmt.Sprintf("Round started against %s portal", target),
			Target:   string(target),
			Accepted: true,
		})

	case "pause":
		if e.state != StateRunning {
			e.mu.Unlock()
			return Snapshot{}, ErrInvalidAction
		}
		e.state = StatePaused
		e.lastTickAt = time.Time{}
		e.appendEventLocked(FeedEvent{
			Type:     "round",
			Message:  "Round paused by host",
			Target:   string(e.target),
			Accepted: true,
		})

	case "resume":
		if e.state != StatePaused {
			e.mu.Unlock()
			return Snapshot{}, ErrInvalidAction
		}
		e.state = StateRunning
		e.lastTickAt = now
		e.appendEventLocked(FeedEvent{
			Type:     "round",
			Message:  "Round resumed by host",
			Target:   string(e.target),
			Accepted: true,
		})

	case "end":
		if e.state != StateRunning && e.state != StatePaused {
			e.mu.Unlock()
			return Snapshot{}, ErrInvalidAction
		}
		e.finishRoundLocked("Round ended by host")

	case "reset":
		if target != "" && attack.ValidTarget(target) {
			e.target = target
		}
		e.state = StateLobby
		e.remaining = e.cfg.RoundDuration
		e.lastTickAt = time.Time{}
		e.totalAttacks = 0
		e.badReleaseVoted = make(map[string]bool)
		e.badReleaseUsed = false
		e.tracker.Reset()
		e.appendEventLocked(FeedEvent{
			Type:     "round",
			Message:  fmt.Sprintf("Ready in lobby for %s portal", e.target),
			Target:   string(e.target),
			Accepted: true,
		})

	default:
		e.mu.Unlock()
		return Snapshot{}, ErrInvalidAction
	}

	targetForCount := e.target
	snap := e.snapshotLocked()
	e.mu.Unlock()

	if count, err := e.executor.ReadyPods(ctx, targetForCount); err == nil {
		e.SetReadyPods(count)
		snap = e.Snapshot()
	}
	e.broadcast(snap)
	return snap, nil
}

// StopAll halts any active attacks in the cluster (host emergency stop).
func (e *Engine) StopAll(ctx context.Context) error {
	if err := e.executor.StopAll(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	e.rushActiveUntil = time.Time{}
	e.slowActiveUntil = time.Time{}
	e.appendEventLocked(FeedEvent{
		Type:     "host",
		Message:  "Host stopped all active attacks",
		Target:   string(e.target),
		Accepted: true,
	})
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.broadcast(snap)
	return nil
}

// RevertBadRelease reverts any faulty overlay commit for the requested (or active) target.
func (e *Engine) RevertBadRelease(ctx context.Context, target attack.Target) (attack.Result, error) {
	e.mu.Lock()
	if target == "" {
		target = e.target
	}
	e.mu.Unlock()
	if !attack.ValidTarget(target) {
		return attack.Result{}, ErrInvalidAction
	}

	res, err := e.executor.RevertBadRelease(ctx, target)
	if err != nil {
		return attack.Result{}, err
	}

	e.mu.Lock()
	e.appendEventLocked(FeedEvent{
		Type:     "host",
		Message:  fmt.Sprintf("Host reverted bad release: %s", res.Summary),
		Target:   string(target),
		Accepted: true,
	})
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.broadcast(snap)
	return res, nil
}

// AttackOutcome summarizes an accepted attack or a structured rejection with retry delay.
type AttackOutcome struct {
	Accepted      bool          `json:"accepted"`
	Summary       string        `json:"summary,omitempty"`
	Error         string        `json:"error,omitempty"`
	RetryAfterSec int           `json:"retry_after_sec,omitempty"`
	Target        attack.Target `json:"target"`
	Attack        attack.Kind   `json:"attack"`
}

// RequestAttack validates player auth, round state, player cooldown and class limits server-side,
// then runs the requested fixed attack through the Executor.
func (e *Engine) RequestAttack(ctx context.Context, token string, kind attack.Kind) (AttackOutcome, error) {
	if !attack.ValidKind(kind) {
		e.metrics.attacksRejected.WithLabelValues("invalid_attack").Inc()
		return AttackOutcome{Error: ErrInvalidAttack.Error()}, ErrInvalidAttack
	}

	e.mu.Lock()
	now := e.now()
	e.advanceClockLocked(now)

	player, ok := e.playersByToken[token]
	if !ok {
		e.mu.Unlock()
		e.metrics.attacksRejected.WithLabelValues("unauthorized").Inc()
		return AttackOutcome{Error: ErrUnauthorized.Error()}, ErrUnauthorized
	}

	if e.state != StateRunning {
		e.mu.Unlock()
		e.metrics.attacksRejected.WithLabelValues("round_not_running").Inc()
		return AttackOutcome{Error: ErrRoundNotRunning.Error()}, ErrRoundNotRunning
	}

	if !player.LastAttack.IsZero() {
		elapsed := now.Sub(player.LastAttack)
		if elapsed < e.cfg.PlayerCooldown {
			wait := ceilSeconds(e.cfg.PlayerCooldown - elapsed)
			e.mu.Unlock()
			e.metrics.attacksRejected.WithLabelValues("player_cooldown").Inc()
			return AttackOutcome{
				Error:         fmt.Sprintf("Wait %ds before your next attack", wait),
				RetryAfterSec: wait,
			}, ErrPlayerCooldown
		}
	}

	if kind == attack.KindKillPod && !e.lastKillAt.IsZero() {
		elapsed := now.Sub(e.lastKillAt)
		if elapsed < e.cfg.KillPodGlobalCooldown {
			wait := ceilSeconds(e.cfg.KillPodGlobalCooldown - elapsed)
			e.mu.Unlock()
			e.metrics.attacksRejected.WithLabelValues("global_limit").Inc()
			return AttackOutcome{
				Error:         fmt.Sprintf("Class cooldown for Kill a Pod (%ds left)", wait),
				RetryAfterSec: wait,
			}, ErrGlobalLimit
		}
	}

	if kind == attack.KindTrafficRush && now.Before(e.rushActiveUntil) {
		wait := ceilSeconds(e.rushActiveUntil.Sub(now))
		e.mu.Unlock()
		e.metrics.attacksRejected.WithLabelValues("global_limit").Inc()
		return AttackOutcome{
			Error:         fmt.Sprintf("Result-Day Rush already running (%ds left)", wait),
			RetryAfterSec: wait,
		}, ErrGlobalLimit
	}

	if kind == attack.KindSlowPod && now.Before(e.slowActiveUntil) {
		wait := ceilSeconds(e.slowActiveUntil.Sub(now))
		e.mu.Unlock()
		e.metrics.attacksRejected.WithLabelValues("global_limit").Inc()
		return AttackOutcome{
			Error:         fmt.Sprintf("A pod is already slowed (%ds left)", wait),
			RetryAfterSec: wait,
		}, ErrGlobalLimit
	}

	if kind == attack.KindBadRelease {
		e.mu.Unlock()
		e.metrics.attacksRejected.WithLabelValues("vote_required").Inc()
		return AttackOutcome{Error: "Bad release requires a class vote via /api/vote"}, ErrInvalidAttack
	}

	target := e.target
	playerID := player.ID
	playerNick := player.Nickname
	// Reserve cooldowns before calling the executor so concurrent taps cannot race past the limit.
	prevPlayerAttack := player.LastAttack
	prevKillAt := e.lastKillAt
	prevRushUntil := e.rushActiveUntil
	prevSlowUntil := e.slowActiveUntil
	player.LastAttack = now
	switch kind {
	case attack.KindKillPod:
		e.lastKillAt = now
	case attack.KindTrafficRush:
		e.rushActiveUntil = now.Add(e.cfg.TrafficRushDuration)
	case attack.KindSlowPod:
		e.slowActiveUntil = now.Add(e.cfg.SlowPodDuration)
	}
	e.mu.Unlock()

	res, err := e.executor.Execute(ctx, target, kind)
	if err != nil {
		// Roll back reserved cooldowns if the attack failed or is not yet enabled.
		e.mu.Lock()
		if p, exists := e.playersByID[playerID]; exists && p.LastAttack.Equal(now) {
			p.LastAttack = prevPlayerAttack
		}
		if kind == attack.KindKillPod && e.lastKillAt.Equal(now) {
			e.lastKillAt = prevKillAt
		}
		if kind == attack.KindTrafficRush && e.rushActiveUntil.Equal(now.Add(e.cfg.TrafficRushDuration)) {
			e.rushActiveUntil = prevRushUntil
		}
		if kind == attack.KindSlowPod && e.slowActiveUntil.Equal(now.Add(e.cfg.SlowPodDuration)) {
			e.slowActiveUntil = prevSlowUntil
		}
		e.mu.Unlock()
		e.metrics.attacksRejected.WithLabelValues("executor_error").Inc()
		return AttackOutcome{Error: err.Error(), Target: target, Attack: kind}, err
	}

	e.metrics.attacksLaunched.WithLabelValues(string(target), string(kind)).Inc()

	e.mu.Lock()
	e.totalAttacks++
	e.board.RecordAttack(playerID, now)
	e.appendEventLocked(FeedEvent{
		Type:     "attack",
		Player:   playerNick,
		Attack:   string(kind),
		Message:  fmt.Sprintf("%s launched %s: %s", playerNick, formatAttackName(kind), res.Summary),
		Target:   string(target),
		Accepted: true,
	})
	snap := e.snapshotLocked()
	e.mu.Unlock()

	if count, err := e.executor.ReadyPods(ctx, target); err == nil {
		e.SetReadyPods(count)
		snap = e.Snapshot()
	}
	e.broadcast(snap)

	return AttackOutcome{
		Accepted: true,
		Summary:  res.Summary,
		Target:   target,
		Attack:   kind,
	}, nil
}

// VoteBadRelease records one player's vote for the once-per-round bad release attack.
func (e *Engine) VoteBadRelease(ctx context.Context, token string) (VoteStatus, error) {
	e.mu.Lock()
	now := e.now()
	e.advanceClockLocked(now)

	player, ok := e.playersByToken[token]
	if !ok {
		e.mu.Unlock()
		return VoteStatus{}, ErrUnauthorized
	}
	if e.state != StateRunning {
		e.mu.Unlock()
		return VoteStatus{}, ErrRoundNotRunning
	}
	if e.badReleaseUsed {
		vs := e.voteStatusLocked()
		e.mu.Unlock()
		return vs, ErrVoteAlreadyUsed
	}

	e.badReleaseVoted[player.ID] = true
	vs := e.voteStatusLocked()
	triggered := vs.Votes >= vs.Required && vs.Required > 0
	target := e.target
	e.appendEventLocked(FeedEvent{
		Type:     "vote",
		Player:   player.Nickname,
		Attack:   string(attack.KindBadRelease),
		Message:  fmt.Sprintf("%s voted for Bad Release (%d/%d)", player.Nickname, vs.Votes, vs.Required),
		Target:   string(target),
		Accepted: true,
	})
	snap := e.snapshotLocked()
	e.mu.Unlock()

	if triggered {
		res, err := e.executor.Execute(ctx, target, attack.KindBadRelease)
		if err == nil {
			e.mu.Lock()
			e.badReleaseUsed = true
			e.totalAttacks++
			e.appendEventLocked(FeedEvent{
				Type:     "attack",
				Attack:   string(attack.KindBadRelease),
				Message:  fmt.Sprintf("Class vote passed! Bad Release triggered: %s", res.Summary),
				Target:   string(target),
				Accepted: true,
			})
			vs = e.voteStatusLocked()
			snap = e.snapshotLocked()
			e.mu.Unlock()
			e.broadcast(snap)
			return vs, nil
		}
		e.broadcast(snap)
		return vs, err
	}

	e.broadcast(snap)
	return vs, nil
}

// RecordProbe ingests one synthetic user probe sample and awards outage bonuses if a new outage starts.
func (e *Engine) RecordProbe(s probe.Sample) {
	e.mu.Lock()
	now := e.now()
	e.advanceClockLocked(now)
	if e.state != StateRunning {
		e.mu.Unlock()
		return
	}

	outageStarted := e.tracker.Record(s)
	stats := e.tracker.Snapshot()
	e.metrics.availability.Set(stats.AvailabilityPct)
	e.metrics.mttrSeconds.Set(stats.MTTRSeconds)

	if outageStarted {
		winners := e.board.AwardOutageBonus(s.At)
		msg := "Portal outage detected!"
		if len(winners) > 0 {
			msg = fmt.Sprintf("Portal outage detected! Bonus awarded to %s", strings.Join(winners, ", "))
		}
		e.appendEventLocked(FeedEvent{
			Type:     "outage",
			Message:  msg,
			Target:   string(e.target),
			Accepted: true,
		})
	}
	snap := e.snapshotLocked()
	e.mu.Unlock()

	e.broadcast(snap)
}

// SetReadyPods updates the cached ready-pod count for the active target.
func (e *Engine) SetReadyPods(count int) {
	e.mu.Lock()
	changed := e.readyPods != count
	e.readyPods = count
	e.metrics.readyPods.Set(float64(count))
	var snap Snapshot
	if changed {
		snap = e.snapshotLocked()
	}
	e.mu.Unlock()

	if changed {
		e.broadcast(snap)
	}
}

// Tick advances the round timer and finishes the round automatically when time runs out.
func (e *Engine) Tick() {
	e.mu.Lock()
	prevState := e.state
	e.advanceClockLocked(e.now())
	shouldBroadcast := e.state == StateRunning || prevState != e.state
	var snap Snapshot
	if shouldBroadcast {
		snap = e.snapshotLocked()
	}
	e.mu.Unlock()

	if shouldBroadcast {
		e.broadcast(snap)
	}
}

// ActiveTarget returns the current round's target and state.
func (e *Engine) ActiveTarget() (attack.Target, RoundState) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.target, e.state
}

// Snapshot returns a thread-safe copy of the full game state.
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.advanceClockLocked(e.now())
	return e.snapshotLocked()
}

func (e *Engine) advanceClockLocked(now time.Time) {
	if e.state != StateRunning || e.lastTickAt.IsZero() {
		return
	}
	elapsed := now.Sub(e.lastTickAt)
	if elapsed < 0 {
		elapsed = 0
	}
	e.lastTickAt = now
	e.remaining -= elapsed
	if e.remaining <= 0 {
		e.remaining = 0
		e.finishRoundLocked("Round time finished")
	}
}

func (e *Engine) finishRoundLocked(reason string) {
	e.state = StateFinished
	e.lastTickAt = time.Time{}
	stats := e.tracker.Snapshot()
	e.board.SaveSummary(score.RoundSummary{
		Target:          string(e.target),
		AvailabilityPct: stats.AvailabilityPct,
		MTTRSeconds:     stats.MTTRSeconds,
		Recoveries:      stats.Recoveries,
		TotalAttacks:    e.totalAttacks,
		P95LatencyMS:    stats.P95LatencyMS,
	})
	e.appendEventLocked(FeedEvent{
		Type:     "round",
		Message:  reason,
		Target:   string(e.target),
		Accepted: true,
	})
}

func (e *Engine) voteStatusLocked() VoteStatus {
	total := len(e.playersByID)
	required := (total / 2) + 1
	if total == 0 {
		required = 1
	}
	return VoteStatus{
		Votes:     len(e.badReleaseVoted),
		Required:  required,
		Triggered: e.badReleaseUsed,
	}
}

func (e *Engine) appendEventLocked(ev FeedEvent) {
	e.nextEventID++
	ev.ID = e.nextEventID
	ev.At = e.now()
	e.events = append([]FeedEvent{ev}, e.events...)
	if len(e.events) > e.cfg.MaxRecentEvents {
		e.events = e.events[:e.cfg.MaxRecentEvents]
	}
}

func (e *Engine) snapshotLocked() Snapshot {
	stats := e.tracker.Snapshot()
	events := make([]FeedEvent, len(e.events))
	copy(events, e.events)

	return Snapshot{
		State:              e.state,
		Target:             e.target,
		RemainingSeconds:   int(e.remaining.Seconds()),
		RoundLengthSeconds: int(e.cfg.RoundDuration.Seconds()),
		ReadyPods:          e.readyPods,
		PlayerCount:        len(e.playersByID),
		TotalAttacks:       e.totalAttacks,
		Stats:              stats,
		ClusterScore:       stats.AvailabilityPct,
		Leaderboard:        e.board.Leaderboard(10),
		Events:             events,
		Comparisons:        e.board.Summaries(),
		Vote:               e.voteStatusLocked(),
		FakeMode:           e.cfg.FakeMode,
		PublicJoinURL:      e.cfg.PublicJoinURL,
		EnabledAttacks:     []attack.Kind{attack.KindKillPod, attack.KindTrafficRush, attack.KindSlowPod, attack.KindBadRelease},
	}
}

func ceilSeconds(d time.Duration) int {
	secs := int(d / time.Second)
	if d%time.Second > 0 {
		secs++
	}
	if secs < 1 {
		return 1
	}
	return secs
}

func formatAttackName(kind attack.Kind) string {
	switch kind {
	case attack.KindKillPod:
		return "Kill a Pod"
	case attack.KindTrafficRush:
		return "Result-Day Rush"
	case attack.KindSlowPod:
		return "Slow Pod"
	case attack.KindBadRelease:
		return "Bad Release"
	default:
		return string(kind)
	}
}
