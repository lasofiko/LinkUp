package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

func seedEditedProfile(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()

	createUser(t, db, 1, "Alice")
	createUser(t, db, 2, "Bob")
	createProfile(t, db, 1)

	if _, err := db.ExecContext(ctx,
		`UPDATE profiles SET city = 'Moscow', available = TRUE WHERE user_id = 1`); err != nil {
		t.Fatalf("seed city: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO profile_interests (user_id, interest, position)
		VALUES (1, 'Go', 0), (1, 'Music', 1)`); err != nil {
		t.Fatalf("seed interests: %v", err)
	}
}

func TestPGProfileRollbackOnInterestFailure(t *testing.T) {
	db := testDB(t)
	seedEditedProfile(t, db)
	ctx := context.Background()
	repo := NewProfileRepository(db)
	service := usecase.NewProfileService(repo)

	before, err := repo.GetProfile(ctx, 1)
	if err != nil {
		t.Fatalf("read initial profile: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
		CREATE FUNCTION test_fail_profile_interest() RETURNS trigger AS $$
		BEGIN
			IF NEW.interest = 'FailMe' THEN
				RAISE EXCEPTION 'injected interest insert failure';
			END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("create failure function: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.ExecContext(context.Background(),
			`DROP FUNCTION IF EXISTS test_fail_profile_interest() CASCADE`); err != nil {
			t.Errorf("cleanup failure function: %v", err)
		}
	})
	if _, err := db.ExecContext(ctx, `
		CREATE TRIGGER test_fail_profile_interest_trigger
		BEFORE INSERT ON profile_interests
		FOR EACH ROW EXECUTE FUNCTION test_fail_profile_interest()`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	updated, err := service.UpdateProfile(ctx, 1, 1, usecase.UpdateProfileInput{
		ExpectedVersion: before.Version,
		City:            "Berlin",
		Interests:       []string{"Chess", "FailMe"},
	})
	if err == nil {
		t.Fatal("expected PostgreSQL insert failure")
	}
	if !reflect.DeepEqual(updated, domain.Profile{}) {
		t.Fatalf("failed edit returned a nonzero profile: %+v", updated)
	}

	after, err := repo.GetProfile(ctx, 1)
	if err != nil {
		t.Fatalf("read after failed edit: %v", err)
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("transaction partially committed:\nbefore=%+v\nafter=%+v", before, after)
	}

	var attemptedInterestRows int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM profile_interests WHERE user_id = 1 AND interest = 'Chess'`,
	).Scan(&attemptedInterestRows); err != nil {
		t.Fatalf("count attempted interests: %v", err)
	}
	if attemptedInterestRows != 0 {
		t.Fatalf("partial interest insert persisted: %d rows", attemptedInterestRows)
	}

	success, err := service.UpdateProfile(ctx, 1, 1, usecase.UpdateProfileInput{
		ExpectedVersion: before.Version,
		City:            "Berlin",
		Interests:       []string{"Chess"},
	})
	if err != nil {
		t.Fatalf("valid edit after rollback: %v", err)
	}
	if success.Version != before.Version+1 || success.City != "Berlin" {
		t.Fatalf("valid edit result: %+v", success)
	}
}

func TestPGProfileHTTPStatusCodes(t *testing.T) {
	db := testDB(t)
	seedEditedProfile(t, db)
	repo := NewProfileRepository(db)
	service := usecase.NewProfileService(repo)

	mux := http.NewServeMux()
	mux.Handle("GET /v1/profiles/{userID}", handler.GetProfileHandler(service))
	mux.Handle("PUT /v1/profiles/{userID}", handler.UpdateProfileHandler(service))
	api := handler.IdentityMiddleware(mux)

	call := func(method, url, actor, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set(handler.DemoUserHeader, actor)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		return w
	}

	const edit = `{"expected_version":1,"city":"Paris","interests":["Art"]}`
	for _, tc := range []struct {
		name, method, url, actor, body string
		wantStatus                     int
		wantCode                       string
	}{
		{"not owner", http.MethodPut, "/v1/profiles/1", "2", edit, 403, "forbidden"},
		{"missing target PUT", http.MethodPut, "/v1/profiles/9", "9", edit, 404, "not_found"},
		{"missing target GET", http.MethodGet, "/v1/profiles/9", "1", "", 404, "not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := call(tc.method, tc.url, tc.actor, tc.body)
			if w.Code != tc.wantStatus {
				t.Fatalf("HTTP %d, want %d: %s", w.Code, tc.wantStatus, w.Body.String())
			}
			var apiErr handler.ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &apiErr); err != nil {
				t.Fatalf("decode API error: %v", err)
			}
			if apiErr.Code != tc.wantCode {
				t.Fatalf("API code %q, want %q", apiErr.Code, tc.wantCode)
			}
		})
	}

	w := call(http.MethodPut, "/v1/profiles/1", "1", edit)
	if w.Code != http.StatusOK {
		t.Fatalf("owner update HTTP %d: %s", w.Code, w.Body.String())
	}
	var saved handler.ProfileResponse
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode successful response: %v", err)
	}
	if saved.Version != 2 || saved.City != "Paris" ||
		!saved.Available || !reflect.DeepEqual(saved.Interests, []string{"Art"}) {
		t.Fatalf("unexpected saved profile: %+v", saved)
	}

	w = call(http.MethodPut, "/v1/profiles/1", "1", edit)
	if w.Code != http.StatusConflict {
		t.Fatalf("stale update HTTP %d: %s", w.Code, w.Body.String())
	}
	var conflict handler.ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("decode conflict response: %v", err)
	}
	if conflict.Code != "version_conflict" {
		t.Fatalf("conflict code %q", conflict.Code)
	}

	w = call(http.MethodGet, "/v1/profiles/1", "1", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET saved profile HTTP %d: %s", w.Code, w.Body.String())
	}
	var current handler.ProfileResponse
	if err := json.Unmarshal(w.Body.Bytes(), &current); err != nil {
		t.Fatalf("decode current profile: %v", err)
	}
	if !reflect.DeepEqual(current, saved) {
		t.Fatalf("stale edit changed persisted data:\nsaved=%+v\ncurrent=%+v", saved, current)
	}
}
