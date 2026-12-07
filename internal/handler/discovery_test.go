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

type DiscoveryFixture struct {
	profiles []domain.Profile
	err      error
}

func (m *DiscoveryFixture) Discover(_ context.Context, _ int) ([]domain.Profile, error) {
	return m.profiles, m.err
}

func TestDiscoveryHandler(t *testing.T) {
	mockProfiles := []domain.Profile{
		{UserID: 2, City: "msk", Interests: []domain.Interest{"chess", "music"}},
		{UserID: 3, City: "spb", Interests: []domain.Interest{"c++", "Politics"}},
		{UserID: 4, City: "msk", Interests: []domain.Interest{"Chess", "docker"}},
	}

	tests := []struct {
		name           string
		userID         int
		query          string
		serviceErr     error
		expectedStatus int
		checkResponse  func(t *testing.T, body string)
	}{
		{
			name:           "successful discovery w/o filters",
			userID:         1,
			query:          "?limit=2&offset=0",
			expectedStatus: http.StatusOK,
			checkResponse: func(t *testing.T, body string) {
				var resp handler.DiscoveryResponse
				if err := json.Unmarshal([]byte(body), &resp); err != nil {
					t.Fatalf("failed to parse response: %v", err)
				}
				if len(resp.Items) != 2 {
					t.Errorf("expected 2 items, got %d", len(resp.Items))
				}
				if resp.Limit != 2 || resp.Offset != 0 {
					t.Errorf("expected limit=2, offset=0, got limit=%d, offset=%d", resp.Limit, resp.Offset)
				}
			},
		},
		{
			name:           "successful discovery with interest filter",
			userID:         1,
			query:          "?interest=Chess",
			expectedStatus: http.StatusOK,
			checkResponse: func(t *testing.T, body string) {
				var resp handler.DiscoveryResponse
				if err := json.Unmarshal([]byte(body), &resp); err != nil {
					t.Fatalf("failed to parse response: %v", err)
				}
				if len(resp.Items) != 2 {
					t.Errorf("expected 2 items matching 'Chess', got %d", len(resp.Items))
				}
				if resp.Items[0].UserID != 2 || resp.Items[1].UserID != 4 {
					t.Errorf("unexpected matched user IDs: %+v", resp.Items)
				}
			},
		},
		{
			name:           "empty items result as empty slice not null",
			userID:         1,
			query:          "?interest=NonExistent",
			expectedStatus: http.StatusOK,
			checkResponse: func(t *testing.T, body string) {
				expected := `{"items":[],"limit":20,"offset":0}`
				if body != expected+"\n" && body != expected {
					t.Errorf("expected json %s, got %s", expected, body)
				}
			},
		},
		{
			name:           "error: unknown parameter",
			userID:         1,
			query:          "?unknown=1",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "error: repeated parameter",
			userID:         1,
			query:          "?limit=10&limit=20",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "error: empty parameter values",
			userID:         1,
			query:          "?limit=",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "error: empty interest value",
			userID:         1,
			query:          "?interest=%20%20",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "error: invalid limit out of range",
			userID:         1,
			query:          "?limit=100",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "error: limit overflow",
			userID:         1,
			query:          "?limit=99999999999999999999999",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "error: missing user in context",
			userID:         0,
			query:          "",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "error: missing profile returns 404",
			userID:         999,
			query:          "",
			serviceErr:     domain.ErrProfileNotFound,
			expectedStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			disc := &DiscoveryFixture{profiles: mockProfiles, err: tt.serviceErr}
			handlerFunc := handler.DiscoveryHandler(disc)

			req := httptest.NewRequest(http.MethodGet, "/v1/me/discovery"+tt.query, nil)
			if tt.userID > 0 {
				req = req.WithContext(handler.WithCurrentUserID(req.Context(), tt.userID))
			}

			rec := httptest.NewRecorder()
			handlerFunc.ServeHTTP(rec, req)

			if rec.Code != tt.expectedStatus {
				t.Errorf("expected status %d, got %d (body: %s)", tt.expectedStatus, rec.Code, rec.Body.String())
			}

			if tt.checkResponse != nil {
				tt.checkResponse(t, rec.Body.String())
			}
		})
	}
}

func TestDiscoveryHandler_WithMiddlewareAndRouter(t *testing.T) {
	mockProfiles := []domain.Profile{
		{UserID: 2, City: "msk", Interests: []domain.Interest{"go", "chess"}},
		{UserID: 3, City: "spb", Interests: []domain.Interest{"music"}},
	}
	disc := &DiscoveryFixture{profiles: mockProfiles, err: nil}

	mux := http.NewServeMux()
	mux.Handle("GET /v1/me/discovery", handler.DiscoveryHandler(disc))
	srv := handler.IdentityMiddleware(mux)

	t.Run("valid X-Demo-User returns 200 through middleware and mux", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/me/discovery?interest=go", nil)
		req.Header.Set(handler.DemoUserHeader, "1")

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d (body: %s)", rec.Code, rec.Body.String())
		}

		var resp handler.DiscoveryResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse response: %v", err)
		}
		if len(resp.Items) != 1 || resp.Items[0].UserID != 2 {
			t.Errorf("expected user 2 in items, got %+v", resp.Items)
		}
	})

	t.Run("missing X-Demo-User header is rejected with 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/me/discovery", nil)

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("invalid X-Demo-User header is rejected with 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/me/discovery", nil)
		req.Header.Set(handler.DemoUserHeader, "0")

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d (body: %s)", rec.Code, rec.Body.String())
		}
	})
}
