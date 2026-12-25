package handler

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/lasofiko/LinkUp/internal/domain"
)

type Recommendations interface {
	Recommend(ctx context.Context, userID int) ([]domain.Profile, error)
}

func RecommendationHandler(recs Recommendations) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
			return
		}

		userID, ok := CurrentUserID(r.Context())
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_request", "no known user id")
			return
		}

		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid query")
			return
		}
		allowedParams := map[string]bool{"limit": true, "offset": true}
		for key, vals := range query {
			if !allowedParams[key] {
				writeError(w, http.StatusBadRequest, "invalid_request", "unknown query parameter: "+key)
				return
			}
			if len(vals) != 1 {
				writeError(w, http.StatusBadRequest, "invalid_request", "repeated query parameter: "+key)
				return
			}
		}

		limit := 20
		if query.Has("limit") {
			parsedLimit, err := strconv.Atoi(query.Get("limit"))
			if err != nil || parsedLimit < 1 || parsedLimit > 100 {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid limit")
				return
			}
			limit = parsedLimit
		}

		offset := 0
		if query.Has("offset") {
			parsedOffset, err := strconv.Atoi(query.Get("offset"))
			if err != nil || parsedOffset < 0 {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid offset")
				return
			}
			offset = parsedOffset
		}

		var profiles []domain.Profile
		var fallback *bool
		if detailed, ok := recs.(interface {
			RecommendWithFallback(context.Context, int) ([]domain.Profile, bool, error)
		}); ok {
			var used bool
			profiles, used, err = detailed.RecommendWithFallback(r.Context(), userID)
			fallback = &used
		} else {
			profiles, err = recs.Recommend(r.Context(), userID)
		}
		if err != nil {
			writeHandlerError(w, err)
			return
		}

		var paged []domain.Profile
		if offset >= len(profiles) {
			paged = []domain.Profile{}
		} else {
			end := offset + limit
			if end > len(profiles) {
				end = len(profiles)
			}
			paged = profiles[offset:end]
		}

		items := make([]DiscoveryItem, 0, len(paged))
		for _, p := range paged {
			ints := make([]string, len(p.Interests))
			for i, inter := range p.Interests {
				ints[i] = string(inter)
			}
			items = append(items, DiscoveryItem{
				UserID:    p.UserID,
				City:      p.City,
				Interests: ints,
			})
		}

		writeJSON(w, http.StatusOK, DiscoveryResponse{
			Items:    items,
			Limit:    limit,
			Offset:   offset,
			Fallback: fallback,
		})
	})
}
