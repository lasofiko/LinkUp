package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
)

type recommendationsFixture struct {
	profiles []domain.Profile
	err      error
}

func (f *recommendationsFixture) Recommend(context.Context, int) ([]domain.Profile, error) {
	return f.profiles, f.err
}

type detailedRecommendations struct {
	profiles []domain.Profile
	fallback bool
}

func (d detailedRecommendations) Recommend(context.Context, int) ([]domain.Profile, error) {
	return d.profiles, nil
}
func (d detailedRecommendations) RecommendWithFallback(context.Context, int) ([]domain.Profile, bool, error) {
	return d.profiles, d.fallback, nil
}

var rankedRecommendations = []domain.Profile{
	{UserID: 13, City: "Moscow", Interests: []domain.Interest{"go", "music"}},
	{UserID: 11, City: "Moscow", Interests: []domain.Interest{"chess", "go", "music"}},
	{UserID: 12, City: "Moscow", Interests: []domain.Interest{"go"}},
}

func TestRecommendationHandlerPaginationAfterRanking(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		wantIDs    []int
		wantLimit  int
		wantOffset int
	}{
		{"default page keeps ranked order", "", []int{13, 11, 12}, 20, 0},
		{"offset slices ranked list", "?limit=2&offset=1", []int{11, 12}, 2, 1},
		{"max page size", "?limit=100", []int{13, 11, 12}, 100, 0},
		{"offset past end is empty", "?offset=10", []int{}, 20, 10},
		{"limit cuts tail", "?limit=1", []int{13}, 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/me/recommendations"+tt.query, nil)
			req = req.WithContext(handler.WithCurrentUserID(req.Context(), 1))
			rec := httptest.NewRecorder()
			handler.RecommendationHandler(&recommendationsFixture{profiles: rankedRecommendations}).ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var response handler.DiscoveryResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			gotIDs := make([]int, len(response.Items))
			for i, item := range response.Items {
				gotIDs[i] = item.UserID
			}
			if !reflect.DeepEqual(gotIDs, tt.wantIDs) {
				t.Fatalf("items=%v, want %v", gotIDs, tt.wantIDs)
			}
			if response.Limit != tt.wantLimit || response.Offset != tt.wantOffset {
				t.Fatalf("limit=%d offset=%d, want %d %d", response.Limit, response.Offset, tt.wantLimit, tt.wantOffset)
			}
			if response.Items == nil {
				t.Fatal("items must be an empty array, not null")
			}
		})
	}
}

func TestRecommendationHandlerValidation(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		userID     int
		query      string
		serviceErr error
		wantStatus int
	}{
		{"unknown parameter", http.MethodGet, 1, "?interest=go", nil, http.StatusBadRequest},
		{"repeated limit", http.MethodGet, 1, "?limit=1&limit=2", nil, http.StatusBadRequest},
		{"empty limit", http.MethodGet, 1, "?limit=", nil, http.StatusBadRequest},
		{"zero limit", http.MethodGet, 1, "?limit=0", nil, http.StatusBadRequest},
		{"limit above window", http.MethodGet, 1, "?limit=101", nil, http.StatusBadRequest},
		{"limit overflow", http.MethodGet, 1, "?limit=99999999999999999999999", nil, http.StatusBadRequest},
		{"negative offset", http.MethodGet, 1, "?offset=-1", nil, http.StatusBadRequest},
		{"malformed query", http.MethodGet, 1, "?limit=%ZZ", nil, http.StatusBadRequest},
		{"missing user", http.MethodGet, 0, "", nil, http.StatusBadRequest},
		{"post rejected", http.MethodPost, 1, "", nil, http.StatusMethodNotAllowed},
		{"profile not found", http.MethodGet, 1, "", fmt.Errorf("target: %w", domain.ErrProfileNotFound), http.StatusNotFound},
		{"timeout", http.MethodGet, 1, "", context.DeadlineExceeded, http.StatusGatewayTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/v1/me/recommendations"+tt.query, nil)
			if tt.userID > 0 {
				req = req.WithContext(handler.WithCurrentUserID(req.Context(), tt.userID))
			}
			rec := httptest.NewRecorder()
			handler.RecommendationHandler(&recommendationsFixture{profiles: rankedRecommendations, err: tt.serviceErr}).ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status=%d, want %d, body=%s", rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestRecommendationHandlerFallbackField(t *testing.T) {
	for _, used := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/v1/me/recommendations", nil)
		req = req.WithContext(handler.WithCurrentUserID(req.Context(), 1))
		rec := httptest.NewRecorder()
		handler.RecommendationHandler(detailedRecommendations{profiles: rankedRecommendations, fallback: used}).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var response handler.DiscoveryResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Fallback == nil || *response.Fallback != used {
			t.Fatalf("fallback=%v, want %v", response.Fallback, used)
		}
	}
}
