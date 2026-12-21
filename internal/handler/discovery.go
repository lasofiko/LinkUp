package handler

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func DiscoveryHandler(disc Discovery) http.Handler {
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
		allowedParams := map[string]bool{"interest": true, "limit": true, "offset": true}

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

		var interestFilter string
		if query.Has("interest") {
			interestFilter = strings.TrimSpace(query.Get("interest"))
			if interestFilter == "" {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid interest")
				return
			}
		}

		limit := 20
		if query.Has("limit") {
			val := query.Get("limit")
			parsedLimit, err := strconv.Atoi(val)
			if err != nil || parsedLimit < 1 || parsedLimit > 50 {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid limit")
				return
			}
			limit = parsedLimit
		}

		offset := 0
		if query.Has("offset") {
			val := query.Get("offset")
			parsedOffset, err := strconv.Atoi(val)
			if err != nil || parsedOffset < 0 {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid offset")
				return
			}
			offset = parsedOffset
		}

		var profiles []domain.Profile
		var fallback *bool
		if detailed, ok := disc.(interface {
			DiscoverWithFallback(context.Context, int) ([]domain.Profile, bool, error)
		}); ok {
			var used bool
			profiles, used, err = detailed.DiscoverWithFallback(r.Context(), userID)
			fallback = &used
		} else {
			profiles, err = disc.Discover(r.Context(), userID)
		}
		if err != nil {
			writeHandlerError(w, err)
			return
		}

		filtered := make([]domain.Profile, 0, len(profiles))
		for _, p := range profiles {
			if interestFilter == "" {
				filtered = append(filtered, p)
				continue
			}

			matched := false
			for _, inter := range p.Interests {
				if strings.EqualFold(strings.TrimSpace(string(inter)), interestFilter) {
					matched = true
					break
				}
			}
			if matched {
				filtered = append(filtered, p)
			}
		}

		var paged []domain.Profile
		if offset >= len(filtered) {
			paged = []domain.Profile{}
		} else {
			end := offset + limit
			if end > len(filtered) {
				end = len(filtered)
			}
			paged = filtered[offset:end]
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

		resp := DiscoveryResponse{
			Items:    items,
			Limit:    limit,
			Offset:   offset,
			Fallback: fallback,
		}

		writeJSON(w, http.StatusOK, resp)
	})
}
