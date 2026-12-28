package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Hemantabhusal/break-my-cluster/game/attack"
	"github.com/Hemantabhusal/break-my-cluster/game/game"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func newTestWebServer() (*Server, *game.Engine, *time.Time) {
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	cfg := game.DefaultConfig("test")
	cfg.FakeMode = true
	cfg.HostToken = "test-host-secret"
	exec := attack.NewFakeExecutor(clock, nil)
	eng := game.NewEngine(cfg, exec, game.NewMetrics(false), clock)
	return NewServer(eng), eng, &now
}

func TestPagesAndHostAuthAndAttackAPI(t *testing.T) {
	srv, _, _ := newTestWebServer()
	h := srv.Handler()

	// Phone page and scoreboard render HTML.
	for _, path := range []string{"/", "/board", "/healthz", "/readyz", "/metrics"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
	}

	// Host endpoint rejects missing or wrong token.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/host/round", strings.NewReader(`{"action":"start","target":"fragile"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("host round without token = %d, want 401", rec.Code)
	}

	// Host starts fragile round.
	req := httptest.NewRequest(http.MethodPost, "/api/host/round", strings.NewReader(`{"action":"start","target":"fragile"}`))
	req.Header.Set("X-Host-Token", "test-host-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("host start round = %d (%s), want 200", rec.Code, rec.Body.String())
	}

	// Player joins and launches kill_pod.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/join", strings.NewReader(`{"nickname":"<script>x</script>"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/join = %d, want 200", rec.Code)
	}
	var joined joinResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &joined); err != nil || joined.Token == "" {
		t.Fatalf("invalid join response: %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/attacks", strings.NewReader(`{"attack":"kill_pod"}`))
	req.Header.Set("Authorization", "Bearer "+joined.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/attacks = %d (%s), want 200", rec.Code, rec.Body.String())
	}

	// Second immediate attack hits 429 cooldown.
	req = httptest.NewRequest(http.MethodPost, "/api/attacks", strings.NewReader(`{"attack":"kill_pod"}`))
	req.Header.Set("Authorization", "Bearer "+joined.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("cooldown attack = %d, want 429", rec.Code)
	}

	// Host removes player.
	req = httptest.NewRequest(http.MethodDelete, "/api/host/players/"+joined.PlayerID, nil)
	req.Header.Set("X-Host-Token", "test-host-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE player = %d, want 200", rec.Code)
	}
}

func TestWebSocketReceivesInitialAndLiveSnapshots(t *testing.T) {
	srv, eng, _ := newTestWebServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.CloseNow() }()

	var initial game.Snapshot
	if err := wsjson.Read(ctx, conn, &initial); err != nil {
		t.Fatalf("ws read initial: %v", err)
	}
	if initial.State != game.StateLobby {
		t.Fatalf("initial ws state = %s, want lobby", initial.State)
	}

	// Trigger a live join event and verify WebSocket pushes updated snapshot.
	if _, err := eng.Join("LivePlayer"); err != nil {
		t.Fatalf("join: %v", err)
	}
	var updated game.Snapshot
	if err := wsjson.Read(ctx, conn, &updated); err != nil {
		t.Fatalf("ws read updated: %v", err)
	}
	if updated.PlayerCount != 1 {
		t.Fatalf("updated ws PlayerCount = %d, want 1", updated.PlayerCount)
	}
}
