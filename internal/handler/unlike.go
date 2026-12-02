package handler

import (
	"net/http"

	"github.com/lasofiko/LinkUp/internal/interaction"
)

// UnlikeHandler revokes the caller's own like through the same pair
// protection protocol as the like handler. The other side's reaction
// is always preserved.
//
// 200 — лайк отозван, либо его не было (идемпотентный повтор);
// 400 — неверный ввод; 404 — неизвестный участник;
// 409 — попытка отозвать лайк у самого себя;
// 403 pair_blocked — пара заблокирована, команда отклонена.
func UnlikeHandler(unlikes Unlikes) http.Handler {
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
		state, err := unlikes.Unlike(r.Context(), userID, targetID)
		if err != nil {
			writeHandlerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pairDTO(userID, targetID, state))
	})
}
