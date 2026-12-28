package score

import (
	"testing"
	"time"
)

func TestScoringAndOutageBonusAttribution(t *testing.T) {
	board := NewBoard(5 * time.Second)
	board.EnsurePlayer("p1", "Alice")
	board.EnsurePlayer("p2", "Bob")

	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	board.RecordAttack("p1", t0)
	board.RecordAttack("p2", t0.Add(7*time.Second))

	// At t+9s, only Bob attacked within the last 5 seconds.
	winners := board.AwardOutageBonus(t0.Add(9 * time.Second))
	if len(winners) != 1 || winners[0] != "Bob" {
		t.Fatalf("winners = %v, want [Bob]", winners)
	}

	lb := board.Leaderboard(10)
	if len(lb) != 2 {
		t.Fatalf("leaderboard len = %d, want 2", len(lb))
	}
	if lb[0].Nickname != "Bob" || lb[0].Points != PointsPerAttack+PointsOutageBonus || lb[0].Outages != 1 {
		t.Fatalf("leader = %+v, want Bob with %d points", lb[0], PointsPerAttack+PointsOutageBonus)
	}
	if lb[1].Nickname != "Alice" || lb[1].Points != PointsPerAttack || lb[1].Outages != 0 {
		t.Fatalf("second = %+v, want Alice with %d points", lb[1], PointsPerAttack)
	}

	// Second call immediately after must not double-award.
	if dup := board.AwardOutageBonus(t0.Add(9 * time.Second)); len(dup) != 0 {
		t.Fatalf("expected no duplicate bonus winners, got %v", dup)
	}
}
