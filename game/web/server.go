package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/Hemantabhusal/break-my-cluster/game/attack"
	"github.com/Hemantabhusal/break-my-cluster/game/game"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

//go:embed static/*
var staticFS embed.FS

// Server exposes the game server's HTML pages, JSON APIs, WebSocket and metrics.
type Server struct {
	engine    *game.Engine
	hostToken string
	static    fs.FS
}

// NewServer constructs the HTTP handler for the game server.
func NewServer(engine *game.Engine) *Server {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	return &Server{
		engine:    engine,
		hostToken: engine.Config().HostToken,
		static:    sub,
	}
}

// Handler returns the root HTTP handler implementing all routes in docs/ARCHITECTURE.md.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", s.serveStaticFile("phone.html", "text/html; charset=utf-8"))
	mux.HandleFunc("GET /board", s.serveStaticFile("board.html", "text/html; charset=utf-8"))
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(s.static))))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ready\n"))
	})
	mux.Handle("GET /metrics", s.engine.MetricsHandler())

	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("POST /api/join", s.handleJoin)
	mux.HandleFunc("POST /api/attacks", s.handleAttack)
	mux.HandleFunc("POST /api/vote", s.handleVote)
	mux.HandleFunc("GET /ws", s.handleWS)

	mux.HandleFunc("POST /api/host/round", s.requireHost(s.handleHostRound))
	mux.HandleFunc("POST /api/host/stop", s.requireHost(s.handleHostStop))
	mux.HandleFunc("POST /api/host/revert", s.requireHost(s.handleHostRevert))
	mux.HandleFunc("DELETE /api/host/players/{id}", s.requireHost(s.handleHostRemovePlayer))

	return mux
}

func (s *Server) serveStaticFile(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(s.static, name)
		if err != nil {
			http.Error(w, "asset not found", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.Snapshot())
}

type joinRequest struct {
	Nickname string `json:"nickname"`
}

type joinResponse struct {
	PlayerID string `json:"player_id"`
	Nickname string `json:"nickname"`
	Token    string `json:"token"`
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	var req joinRequest
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	p, err := s.engine.Join(req.Nickname)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, joinResponse{
		PlayerID: p.ID,
		Nickname: p.Nickname,
		Token:    p.Token,
	})
}

type attackRequest struct {
	Attack string `json:"attack"`
}

func (s *Server) handleAttack(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": game.ErrUnauthorized.Error()})
		return
	}

	var req attackRequest
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	out, err := s.engine.RequestAttack(r.Context(), token, attack.Kind(strings.TrimSpace(req.Attack)))
	if err != nil {
		writeJSON(w, statusForError(err), out)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleVote(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": game.ErrUnauthorized.Error()})
		return
	}

	vs, err := s.engine.VoteBadRelease(r.Context(), token)
	if err != nil {
		writeJSON(w, statusForError(err), map[string]any{
			"error": err.Error(),
			"vote":  vs,
		})
		return
	}
	writeJSON(w, http.StatusOK, vs)
}

type hostRoundRequest struct {
	Action string `json:"action"`
	Target string `json:"target"`
}

func (s *Server) handleHostRound(w http.ResponseWriter, r *http.Request) {
	var req hostRoundRequest
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	snap, err := s.engine.RoundAction(
		r.Context(),
		strings.TrimSpace(req.Action),
		attack.Target(strings.TrimSpace(req.Target)),
	)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleHostStop(w http.ResponseWriter, r *http.Request) {
	if err := s.engine.StopAll(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"stopped": true})
}

type hostRevertRequest struct {
	Target string `json:"target"`
}

func (s *Server) handleHostRevert(w http.ResponseWriter, r *http.Request) {
	var req hostRevertRequest
	_ = readJSON(r, &req)
	res, err := s.engine.RevertBadRelease(r.Context(), attack.Target(strings.TrimSpace(req.Target)))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reverted": true, "summary": res.Summary})
}

func (s *Server) handleHostRemovePlayer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.engine.RemovePlayer(id); err != nil {
		writeJSON(w, statusForError(err), map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer func() {
		_ = conn.CloseNow()
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Pump incoming control frames so close/ping frames are handled promptly.
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()

	ch, unsub := s.engine.Subscribe()
	defer unsub()

	send := func(snap game.Snapshot) error {
		writeCtx, wCancel := context.WithTimeout(ctx, 5*time.Second)
		defer wCancel()
		return wsjson.Write(writeCtx, conn, snap)
	}

	if err := send(s.engine.Snapshot()); err != nil {
		return
	}

	for {
		select {
		case <-ctx.Done():
			_ = conn.Close(websocket.StatusNormalClosure, "")
			return
		case snap := <-ch:
			if err := send(snap); err != nil {
				return
			}
		}
	}
}

func (s *Server) requireHost(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		provided := r.Header.Get("X-Host-Token")
		if provided == "" {
			provided = bearerToken(r)
		}
		if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), []byte(s.hostToken)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid host token"})
			return
		}
		next(w, r)
	}
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

func readJSON(r *http.Request, dst any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, 8192))
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return errors.New("empty body")
	}
	return json.Unmarshal(body, dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func statusForError(err error) int {
	switch {
	case errors.Is(err, game.ErrUnauthorized):
		return http.StatusUnauthorized
	case errors.Is(err, game.ErrPlayerCooldown), errors.Is(err, game.ErrGlobalLimit):
		return http.StatusTooManyRequests
	case errors.Is(err, game.ErrRoundNotRunning), errors.Is(err, game.ErrVoteAlreadyUsed), errors.Is(err, attack.ErrNoReadyPods):
		return http.StatusConflict
	case errors.Is(err, game.ErrPlayerNotFound):
		return http.StatusNotFound
	case errors.Is(err, attack.ErrNotImplemented):
		return http.StatusNotImplemented
	default:
		return http.StatusBadRequest
	}
}
