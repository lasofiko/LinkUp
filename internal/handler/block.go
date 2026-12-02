package handler

import (
	"net/http"

	"github.com/lasofiko/LinkUp/internal/interaction"
)

// BlockHandler blocks a pair using the same user identity as the like handler.
func BlockHandler(blocks Blocks) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actorID, targetID, ok := requestIDs(r)
		if !ok || !emptyBody(r) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid request")
			return
		}
		if actorID == targetID {
			writeHandlerError(w, interaction.ErrSameUser)
			return
		}
		state, err := blocks.Block(r.Context(), actorID, targetID)
		if err != nil {
			writeHandlerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pairDTO(actorID, targetID, state))
	})
}
