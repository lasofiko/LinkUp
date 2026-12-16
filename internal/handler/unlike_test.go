package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

func TestUnlikeHTTP(t *testing.T) {
	f := newHTTPReactFixture()
	mux := http.NewServeMux()
	mux.Handle("PUT /v1/me/likes/{targetID}", LikeHandler(usecase.NewReactService(f, f, f)))
	mux.Handle("DELETE /v1/me/likes/{targetID}", UnlikeHandler(usecase.NewUnlikeService(f, f)))
	mux.Handle("PUT /v1/me/blocks/{targetID}", BlockHandler(usecase.NewBlockService(f, &httpBlockStore{f: f})))

	call := func(method, path, user string) (int, PairResponse) {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		if user != "" {
			r.Header.Set(DemoUserHeader, user)
		}
		w := httptest.NewRecorder()
		IdentityMiddleware(mux).ServeHTTP(w, r)
		var pair PairResponse
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &pair); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, pair
	}

	// Отзыв без реакции — успешный no-op.
	if code, pair := call("DELETE", "/v1/me/likes/2", "1"); code != http.StatusOK || pair != (PairResponse{TargetID: 2}) {
		t.Fatalf("unlike without reaction: code=%d pair=%+v", code, pair)
	}
	if f.saves != 0 {
		t.Fatalf("noop must not save: saves=%d", f.saves)
	}

	if code, _ := call("PUT", "/v1/me/likes/2", "1"); code != http.StatusOK {
		t.Fatalf("like: code=%d", code)
	}

	// Отзыв одиночного лайка.
	if code, pair := call("DELETE", "/v1/me/likes/2", "1"); code != http.StatusOK || pair != (PairResponse{TargetID: 2}) {
		t.Fatalf("unlike: code=%d pair=%+v", code, pair)
	}
	// Повтор — тот же ответ без новой записи.
	if code, pair := call("DELETE", "/v1/me/likes/2", "1"); code != http.StatusOK || pair != (PairResponse{TargetID: 2}) {
		t.Fatalf("repeat unlike: code=%d pair=%+v", code, pair)
	}
	if f.saves != 2 {
		t.Fatalf("like+unlike must save twice, repeats are free: saves=%d", f.saves)
	}

	// Взаимная пара: отзыв сохраняет реакцию второй стороны.
	if code, _ := call("PUT", "/v1/me/likes/2", "1"); code != http.StatusOK {
		t.Fatalf("like: code=%d", code)
	}
	if code, _ := call("PUT", "/v1/me/likes/1", "2"); code != http.StatusOK {
		t.Fatalf("counter like: code=%d", code)
	}
	code, pair := call("DELETE", "/v1/me/likes/2", "1")
	want := PairResponse{TargetID: 2, LikedBy: true}
	if code != http.StatusOK || pair != want {
		t.Fatalf("unlike from mutual: code=%d pair=%+v, want %+v", code, pair, want)
	}

	// Отзыв после блока разрешён: блок остаётся, реакция второй стороны сохраняется.
	if code, _ := call("PUT", "/v1/me/likes/2", "1"); code != http.StatusOK {
		t.Fatalf("like before block: code=%d", code)
	}
	if code, _ := call("PUT", "/v1/me/likes/1", "2"); code != http.StatusOK {
		t.Fatalf("counter like before block: code=%d", code)
	}
	if code, pair := call("PUT", "/v1/me/blocks/2", "1"); code != http.StatusOK || !pair.Blocked {
		t.Fatalf("block: code=%d pair=%+v", code, pair)
	}
	code, pair = call("DELETE", "/v1/me/likes/2", "1")
	if code != http.StatusOK || pair != (PairResponse{TargetID: 2, LikedBy: true, Blocked: true}) {
		t.Fatalf("revoke after block: code=%d pair=%+v", code, pair)
	}
	if code, _ := call("PUT", "/v1/me/likes/2", "1"); code != http.StatusForbidden {
		t.Fatalf("new like after block must be forbidden: code=%d", code)
	}
}

func TestUnlikeHTTPValidation(t *testing.T) {
	f := newHTTPReactFixture()
	mux := http.NewServeMux()
	mux.Handle("DELETE /v1/me/likes/{targetID}", UnlikeHandler(usecase.NewUnlikeService(f, f)))
	h := IdentityMiddleware(mux)

	for _, tt := range []struct {
		name, path, user string
		status           int
		code             string
	}{
		{"zero ID", "/v1/me/likes/0", "1", 400, "invalid_request"},
		{"text ID", "/v1/me/likes/abc", "1", 400, "invalid_request"},
		{"missing user", "/v1/me/likes/2", "", 400, "invalid_request"},
		{"self unlike", "/v1/me/likes/1", "1", 409, "invalid_transition"},
		{"missing target", "/v1/me/likes/3", "1", 404, "not_found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodDelete, tt.path, nil)
			if tt.user != "" {
				r.Header.Set(DemoUserHeader, tt.user)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			var apiErr ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &apiErr); err != nil {
				t.Fatal(err)
			}
			if w.Code != tt.status || apiErr.Code != tt.code {
				t.Fatalf("status=%d error=%+v; want %d %s", w.Code, apiErr, tt.status, tt.code)
			}
		})
	}
	if f.saves != 0 {
		t.Fatalf("invalid requests changed store: saves=%d", f.saves)
	}
}

func TestUnlikeHTTPBlockedPair(t *testing.T) {
	f := newHTTPReactFixture()
	pair, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	f.states[pair] = interaction.State{Pair: pair, FirstLikesSecond: true, Blocked: true}

	mux := http.NewServeMux()
	mux.Handle("DELETE /v1/me/likes/{targetID}", UnlikeHandler(usecase.NewUnlikeService(f, f)))
	h := IdentityMiddleware(mux)

	r := httptest.NewRequest(http.MethodDelete, "/v1/me/likes/2", nil)
	r.Header.Set(DemoUserHeader, "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	var resp PairResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || resp != (PairResponse{TargetID: 2, Blocked: true}) {
		t.Fatalf("status=%d resp=%+v", w.Code, resp)
	}
	if f.saves != 1 || f.states[pair] != (interaction.State{Pair: pair, Blocked: true}) {
		t.Fatalf("revoke after block must save once: saves=%d state=%+v", f.saves, f.states[pair])
	}
}
