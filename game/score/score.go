package score

import (
	"sort"
	"sync"
	"time"
)

const (
	PointsPerAttack   = 10
	PointsOutageBonus = 25
)

// PlayerEntry holds one player's score summary for the leaderboard.
type PlayerEntry struct {
	ID       string `json:"id"`
	Nickname string `json:"nickname"`
	Points   int    `json:"points"`
	Attacks  int    `json:"attacks"`
	Outages  int    `json:"outages"`
}

// RoundSummary stores the final measured comparison metrics for one completed round.
type RoundSummary struct {
	Target          string  `json:"target"`
	AvailabilityPct float64 `json:"availability_pct"`
	MTTRSeconds     float64 `json:"mttr_seconds"`
	Recoveries      int     `json:"recoveries"`
	TotalAttacks    int     `json:"total_attacks"`
	P95LatencyMS    float64 `json:"p95_latency_ms"`
}

type recentAttack struct {
	playerID string
	at       time.Time
}

// Board tracks player scores, outage attribution bonuses and round comparison results.
type Board struct {
	mu            sync.Mutex
	players       map[string]*PlayerEntry
	recentAttacks []recentAttack
	bonusWindow   time.Duration
	summaries     map[string]RoundSummary
}

// NewBoard creates a score board with the given outage-attribution bonus window.
func NewBoard(bonusWindow time.Duration) *Board {
	if bonusWindow <= 0 {
		bonusWindow = 5 * time.Second
	}
	return &Board{
		players:     make(map[string]*PlayerEntry),
		bonusWindow: bonusWindow,
		summaries:   make(map[string]RoundSummary),
	}
}

// EnsurePlayer registers or updates a player's display name.
func (b *Board) EnsurePlayer(id, nickname string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if existing, ok := b.players[id]; ok {
		existing.Nickname = nickname
		return
	}
	b.players[id] = &PlayerEntry{
		ID:       id,
		Nickname: nickname,
	}
}

// RemovePlayer deletes a player from the scoreboard.
func (b *Board) RemovePlayer(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.players, id)
}

// RecordAttack awards base points for an accepted attack and remembers it for outage bonus attribution.
func (b *Board) RecordAttack(playerID string, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.players[playerID]
	if !ok {
		return
	}
	entry.Points += PointsPerAttack
	entry.Attacks++
	b.recentAttacks = append(b.recentAttacks, recentAttack{playerID: playerID, at: at})
	b.pruneLocked(at)
}

// AwardOutageBonus credits players who launched an attack shortly before the portal became unavailable.
func (b *Board) AwardOutageBonus(at time.Time) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(at)

	credited := make(map[string]bool)
	var winners []string
	for _, ra := range b.recentAttacks {
		if credited[ra.playerID] {
			continue
		}
		if entry, ok := b.players[ra.playerID]; ok {
			entry.Points += PointsOutageBonus
			entry.Outages++
			credited[ra.playerID] = true
			winners = append(winners, entry.Nickname)
		}
	}
	// Clear attributed attacks so one outage only awards bonuses once.
	b.recentAttacks = b.recentAttacks[:0]
	return winners
}

func (b *Board) pruneLocked(now time.Time) {
	cutoff := now.Add(-b.bonusWindow)
	keep := b.recentAttacks[:0]
	for _, ra := range b.recentAttacks {
		if !ra.at.Before(cutoff) {
			keep = append(keep, ra)
		}
	}
	b.recentAttacks = keep
}

// ResetRoundScores zeroes per-round player scores while keeping joined players and saved round summaries.
func (b *Board) ResetRoundScores() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.players {
		p.Points = 0
		p.Attacks = 0
		p.Outages = 0
	}
	b.recentAttacks = b.recentAttacks[:0]
}

// SaveSummary stores the completed round result for fragile vs resilient side-by-side comparison.
func (b *Board) SaveSummary(s RoundSummary) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.summaries[s.Target] = s
}

// Summaries returns saved round summaries keyed by target name.
func (b *Board) Summaries() map[string]RoundSummary {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]RoundSummary, len(b.summaries))
	for k, v := range b.summaries {
		out[k] = v
	}
	return out
}

// Leaderboard returns up to limit top players sorted by points descending.
func (b *Board) Leaderboard(limit int) []PlayerEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	entries := make([]PlayerEntry, 0, len(b.players))
	for _, p := range b.players {
		entries = append(entries, *p)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Points != entries[j].Points {
			return entries[i].Points > entries[j].Points
		}
		if entries[i].Attacks != entries[j].Attacks {
			return entries[i].Attacks > entries[j].Attacks
		}
		return entries[i].Nickname < entries[j].Nickname
	})
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	return entries
}
