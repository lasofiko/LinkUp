package handler

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/profileclient"
	"github.com/lasofiko/LinkUp/internal/usecase"
	"io"
	"net"
	"net/http"
	"strconv"
)

func requestIDs(r *http.Request) (int, int, bool) {
	if r.URL.RawQuery != "" {
		return 0, 0, false
	}
	userID, ok := CurrentUserID(r.Context())
	if !ok {
		return 0, 0, false
	}
	target, ok := positiveID(r.PathValue("targetID"))
	return userID, target, ok
}

func positiveID(raw string) (int, bool) {
	if raw == "" || raw[0] == '0' {
		return 0, false
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	id, err := strconv.Atoi(raw)
	return id, err == nil && id > 0
}

func emptyBody(r *http.Request) bool {
	if r.Body == nil {
		return true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1))
	return err == nil && len(body) == 0
}

func pairDTO(userID, targetID int, state interaction.State) PairResponse {
	var matchID *string
	if state.IsMutual() {
		id := strconv.FormatInt(state.MatchID, 10)
		if state.MatchID == 0 {
			id = strconv.Itoa(state.Pair.FirstUserID) + ":" + strconv.Itoa(state.Pair.SecondUserID)
		}
		matchID = &id
	}
	return PairResponse{
		TargetID: targetID,
		Liked:    state.HasLike(userID, targetID),
		LikedBy:  state.HasLike(targetID, userID),
		Mutual:   state.IsMutual(),
		Blocked:  state.Blocked,
		MatchID:  matchID,
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	if recorder, ok := w.(*captureWriter); ok {
		recorder.code = code
	}
	writeJSON(w, status, ErrorResponse{Code: code, Message: message})
}

func writeHandlerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrNotReady):
		writeError(w, http.StatusServiceUnavailable, "not_ready", "backend is not ready")
	case errors.Is(err, domain.ErrOverloaded):
		writeError(w, http.StatusServiceUnavailable, "overloaded", "request queue is full")
	case errors.Is(err, domain.ErrCommitUnconfirmed):
		writeError(w, http.StatusServiceUnavailable, "commit_unconfirmed", "commit outcome is unknown; check current state")
	case errors.Is(err, domain.ErrTransactionRetryable):
		writeError(w, http.StatusServiceUnavailable, "transaction_retryable", "transaction failed; retry the request")
	case errors.Is(err, usecase.ErrInvalidBlockID), errors.Is(err, usecase.ErrInvalidUnlikeID), errors.Is(err, interaction.ErrInvalidPair), errors.Is(err, domain.ErrInvalidProfileEdit):
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid request")
	case errors.Is(err, usecase.ErrPairBlocked):
		writeError(w, http.StatusForbidden, "pair_blocked", "pair is blocked")
	case errors.Is(err, usecase.ErrReactionUnavailable):
		writeError(w, http.StatusForbidden, "reaction_unavailable", "reaction is unavailable")
	case errors.Is(err, domain.ErrUserNotFound), errors.Is(err, domain.ErrProfileNotFound):
		writeError(w, http.StatusNotFound, "not_found", "required user or profile was not found")
	case errors.Is(err, domain.ErrProfileForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "cannot edit another user's profile")
	case errors.Is(err, domain.ErrVersionConflict):
		writeError(w, http.StatusConflict, "version_conflict", "profile has a newer version")
	case errors.Is(err, interaction.ErrSameUser):
		writeError(w, http.StatusConflict, "invalid_transition", "cannot interact with yourself")
	case errors.Is(err, profileclient.ErrTimeout):
		writeError(w, http.StatusGatewayTimeout, "dependency_timeout", "profile service timed out")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "dependency_timeout", "command timed out")
	case errors.Is(err, profileclient.ErrDependency):
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			writeError(w, http.StatusGatewayTimeout, "dependency_timeout", "profile service timed out")
			return
		}
		writeError(w, http.StatusBadGateway, "dependency_failure", "profile service failed")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "internal error")
	}
}

// LikeHandler applies a directed like through ReactService and returns its pair state.
func LikeHandler(reactions Reactions) http.Handler {
	return pairCommand(reactions.React)
}

// UnlikeHandler removes only the caller's reaction, including after a block.
func UnlikeHandler(unlikes Unlikes) http.Handler {
	return pairCommand(unlikes.Unlike)
}

// BlockHandler blocks both directions without removing existing reactions.
func BlockHandler(blocks Blocks) http.Handler {
	return pairCommand(blocks.Block)
}

func pairCommand(run func(context.Context, int, int) (interaction.State, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, targetID, ok := requestIDs(r)
		if !ok || !emptyBody(r) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid request")
			return
		}
		if userID == targetID {
			writeHandlerError(w, interaction.ErrSameUser)
			return
		}
		state, err := run(r.Context(), userID, targetID)
		if err != nil {
			writeHandlerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pairDTO(userID, targetID, state))
	})
}

// PairHandler reads the same store used by ReactService, without applying a like.
func PairHandler(pairs Pairs) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, targetID, ok := requestIDs(r)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid request")
			return
		}
		pair, err := interaction.NewPair(userID, targetID)
		if err != nil {
			writeHandlerError(w, err)
			return
		}
		state, found, err := pairs.Load(r.Context(), pair)
		if err != nil {
			writeHandlerError(w, err)
			return
		}
		if !found {
			state = interaction.State{}
		} else if state.Pair != pair {
			writeHandlerError(w, interaction.ErrStatePair)
			return
		}
		writeJSON(w, http.StatusOK, pairDTO(userID, targetID, state))
	})
}
