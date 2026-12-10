package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

func TestBlockHTTP(t *testing.T) {
	f := newHTTPReactFixture()
	blocks := usecase.NewBlockService(f, &httpBlockStore{f: f})
	mux := http.NewServeMux()
	mux.Handle("PUT /v1/me/blocks/{targetID}", BlockHandler(blocks))
	mux.Handle("PUT /v1/me/likes/{targetID}", LikeHandler(usecase.NewReactService(f, f, f)))
	mux.Handle("GET /v1/me/pairs/{targetID}", PairHandler(f))
	h := IdentityMiddleware(mux)
	for _, tt := range []struct {
		path, header, body string
		status             int
	}{
		{"/v1/me/blocks/2", "1", "", 200},
		{"/v1/me/blocks/2", "1", "", 200},
		{"/v1/me/blocks/0", "1", "", 400},
		{"/v1/me/blocks/2", "", "", 400},
		{"/v1/me/blocks/1", "1", "", 409},
		{"/v1/me/blocks/2", "1", "{}", 400},
		{"/v1/me/blocks/2?actor=2", "1", "", 400},
		{"/v1/me/blocks/3", "1", "", 404},
		{"/v1/me/blocks/2", "3", "", 404},
	} {
		r := httptest.NewRequest(http.MethodPut, tt.path, strings.NewReader(tt.body))
		if tt.header != "" {
			r.Header.Set(DemoUserHeader, tt.header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tt.status {
			t.Fatalf("%s: got %d, want %d: %s", tt.path, w.Code, tt.status, w.Body.String())
		}
		if w.Code == 200 {
			var got BlockResponse
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got != (BlockResponse{TargetID: 2, Blocked: true}) {
				t.Fatalf("response: %+v, %v", got, err)
			}
		}
	}
	if f.saves != 1 {
		t.Fatalf("repeated block saved %d times", f.saves)
	}
	like := httptest.NewRequest(http.MethodPut, "/v1/me/likes/2", nil)
	like.Header.Set(DemoUserHeader, "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, like)
	if w.Code != http.StatusForbidden || f.saves != 1 {
		t.Fatalf("like after block: status=%d saves=%d", w.Code, f.saves)
	}
	get := httptest.NewRequest(http.MethodGet, "/v1/me/pairs/2", nil)
	get.Header.Set(DemoUserHeader, "1")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, get)
	var pair PairResponse
	if err := json.Unmarshal(w.Body.Bytes(), &pair); err != nil || w.Code != http.StatusOK || pair != (PairResponse{TargetID: 2, Blocked: true}) {
		t.Fatalf("pair after block: status=%d pair=%+v err=%v", w.Code, pair, err)
	}
}

func TestBlockHTTPPreservesMutualLikesAndReturnsCommonDTO(t *testing.T) {
	f := newHTTPReactFixture()
	mux := http.NewServeMux()
	mux.Handle("PUT /v1/me/likes/{targetID}", LikeHandler(usecase.NewReactService(f, f, f)))
	mux.Handle("PUT /v1/me/blocks/{targetID}", BlockHandler(usecase.NewBlockService(f, &httpBlockStore{f: f})))
	mux.Handle("GET /v1/me/pairs/{targetID}", PairHandler(f))
	h := IdentityMiddleware(mux)
	for _, command := range []struct{ path, user string }{
		{"/v1/me/likes/2", "1"}, {"/v1/me/likes/1", "2"},
	} {
		if code, _, _ := pairRequest(t, h, http.MethodPut, command.path, command.user, ""); code != 200 {
			t.Fatalf("like: %d", code)
		}
	}
	for _, command := range []struct {
		method, path, user string
		target             int
	}{
		{http.MethodPut, "/v1/me/blocks/2", "1", 2},
		{http.MethodPut, "/v1/me/blocks/1", "2", 1},
		{http.MethodGet, "/v1/me/pairs/2", "1", 2},
	} {
		req := httptest.NewRequest(command.method, command.path, nil)
		req.Header.Set(DemoUserHeader, command.user)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var fields map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil || w.Code != 200 {
			t.Fatalf("pair result: %d %s, %v", w.Code, w.Body.String(), err)
		}
		if len(fields) != 6 || fields["target_id"] != float64(command.target) || fields["liked"] != true ||
			fields["liked_by"] != true || fields["mutual"] != false || fields["blocked"] != true {
			t.Fatalf("unexpected pair fields: %v", fields)
		}
		if id, ok := fields["match_id"]; !ok || id != nil {
			t.Fatalf("blocked match_id must be null: %v", fields)
		}
	}
	if f.saves != 3 {
		t.Fatalf("repeat block must not save: %d", f.saves)
	}
}

// This test adapter applies the same state transition as the shared memory
// store, while retaining the existing HTTP fixture's save counter.
type httpBlockStore struct{ f *httpReactFixture }

func (s *httpBlockStore) Block(_ context.Context, pair interaction.Pair) (interaction.State, error) {
	state, ok := s.f.states[pair]
	if !ok {
		state.Pair = pair
	}
	if !state.Blocked {
		state.Blocked = true
		if err := s.f.Save(context.Background(), state); err != nil {
			return interaction.State{}, err
		}
	}
	return state, nil
}
