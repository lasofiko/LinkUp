package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
)

type detailedDiscovery struct{ fallback bool }

func (d detailedDiscovery) Discover(context.Context, int) ([]domain.Profile, error) {
	return []domain.Profile{}, nil
}
func (d detailedDiscovery) DiscoverWithFallback(context.Context, int) ([]domain.Profile, bool, error) {
	return []domain.Profile{}, d.fallback, nil
}

func TestDiscoveryReportsRankingFallback(t *testing.T) {
	for _, used := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/v1/me/discovery", nil)
		req = req.WithContext(handler.WithCurrentUserID(req.Context(), 1))
		recorder := httptest.NewRecorder()
		handler.DiscoveryHandler(detailedDiscovery{fallback: used}).ServeHTTP(recorder, req)
		if recorder.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", recorder.Code, recorder.Body.String())
		}
		var response handler.DiscoveryResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Fallback == nil || *response.Fallback != used {
			t.Fatalf("fallback field missing or wrong: %+v", response)
		}
	}
}
