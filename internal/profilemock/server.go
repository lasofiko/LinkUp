package profilemock

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lasofiko/LinkUp/internal/domain"
)

type ProfileSource interface {
	GetProfile(context.Context, int) (domain.Profile, error)
}

// Pinger — опциональное расширение источника профилей: позволяет
// эндпоинту /healthz проверять доступность БД, а не только сам факт
// запуска HTTP-сервера.
type Pinger interface {
	Ping(context.Context) error
}

type Server struct {
	mu     sync.RWMutex
	mode   string
	source ProfileSource
}

func NewHandler() http.Handler {
	return newHandler(demoProfileSource{}, true)
}

func NewHandlerWithSource(source ProfileSource) http.Handler {
	return newHandler(source, false)
}

func newHandler(source ProfileSource, allowTestModes bool) http.Handler {
	server := &Server{mode: "ok", source: source}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/profiles/{userID}", server.getProfile)
	mux.HandleFunc("GET /healthz", server.healthz)
	if allowTestModes {
		mux.HandleFunc("PUT /__admin/mode/{mode}", server.setMode)
	}
	return mux
}

type demoProfileSource struct{}

func (demoProfileSource) GetProfile(ctx context.Context, userID int) (domain.Profile, error) {
	if err := ctx.Err(); err != nil {
		return domain.Profile{}, err
	}
	p, ok := demoProfile(userID)
	if !ok {
		return domain.Profile{}, domain.ErrProfileNotFound
	}
	interests := make([]domain.Interest, len(p.Interests))
	for i, interest := range p.Interests {
		interests[i] = domain.Interest(interest)
	}
	return domain.Profile{
		UserID: p.UserID, City: p.City, Interests: interests, Available: p.Available,
	}, nil
}

// healthz отвечает 200, пока источник профилей доступен. Источник без
// поддержки Ping (демо-режим) считается здоровым по умолчанию.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if p, ok := s.source.(Pinger); ok {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := p.Ping(ctx); err != nil {
			writeError(w, http.StatusServiceUnavailable, "profile storage unavailable")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) getMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mode
}

func (s *Server) setMode(w http.ResponseWriter, r *http.Request) {
	mode := r.PathValue("mode")
	switch mode {
	case "ok", "missing", "error", "slow", "large":
	default:
		writeError(w, http.StatusBadRequest, "invalid mode")
		return
	}
	s.mu.Lock()
	s.mode = mode
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"mode": mode})
}

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	rawID := r.PathValue("userID")
	if rawID == "" || rawID[0] == '0' {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}
	for _, ch := range rawID {
		if ch < '0' || ch > '9' {
			writeError(w, http.StatusBadRequest, "invalid user ID")
			return
		}
	}
	userID, err := strconv.Atoi(rawID)
	if err != nil || userID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}

	mode := s.getMode()
	switch mode {
	case "missing":
		writeError(w, http.StatusNotFound, "profile not found")
		return
	case "error":
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	case "slow":
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
	}

	p, err := s.source.GetProfile(r.Context(), userID)
	if r.Context().Err() != nil {
		return
	}
	if errors.Is(err, domain.ErrProfileNotFound) {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	interests := make([]string, len(p.Interests))
	for i, interest := range p.Interests {
		interests[i] = string(interest)
	}
	response := profileResponse{
		UserID: p.UserID, City: p.City, Interests: interests, Available: p.Available,
	}
	if mode == "large" {
		response.City = strings.Repeat("M", 128<<10)
	}
	writeJSON(w, http.StatusOK, response)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
