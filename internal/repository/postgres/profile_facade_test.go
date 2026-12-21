package postgres

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/profileclient"
	"github.com/lasofiko/LinkUp/internal/profilemock"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

func TestPGProfileFacadeReadsLatestEdit(t *testing.T) {
	db := testDB(t)
	createUser(t, db, 1, "Alice")
	createProfile(t, db, 1)

	ctx := context.Background()
	repo := NewProfileRepository(db)
	service := usecase.NewProfileService(repo)
	first, err := service.UpdateProfile(ctx, 1, 1, usecase.UpdateProfileInput{
		ExpectedVersion: 1,
		City:            "Moscow",
		Interests:       []string{"Go"},
	})
	if err != nil {
		t.Fatalf("initial edit: %v", err)
	}

	server := httptest.NewServer(profilemock.NewHandlerWithSource(repo))
	defer server.Close()
	client, err := profileclient.NewClient(server.URL, server.Client(), profileclient.DefaultMaxBodyBytes)
	if err != nil {
		t.Fatalf("create profile client: %v", err)
	}

	got, err := client.GetProfile(ctx, 1)
	if err != nil || got.City != first.City || !reflect.DeepEqual(got.Interests, first.Interests) {
		t.Fatalf("first HTTP read: profile=%+v err=%v", got, err)
	}

	second, err := service.UpdateProfile(ctx, 1, 1, usecase.UpdateProfileInput{
		ExpectedVersion: first.Version,
		City:            "Berlin",
		Interests:       []string{"Chess", "Music"},
	})
	if err != nil {
		t.Fatalf("second edit: %v", err)
	}
	got, err = client.GetProfile(ctx, 1)
	if err != nil {
		t.Fatalf("fresh HTTP read: %v", err)
	}
	if got.City != second.City || !reflect.DeepEqual(got.Interests, second.Interests) || !got.Available {
		t.Fatalf("Profile API returned stale profile: got=%+v latest=%+v", got, second)
	}

	_, err = client.GetProfile(ctx, 999)
	if !errors.Is(err, domain.ErrProfileNotFound) {
		t.Fatalf("missing profile: got %v, want ErrProfileNotFound", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, server.URL+"/__admin/mode/large", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("switch mode: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch mode: HTTP %d", resp.StatusCode)
	}
	_, err = client.GetProfile(ctx, 1)
	if !errors.Is(err, profileclient.ErrDependency) {
		t.Fatalf("large response: got %v, want ErrDependency", err)
	}
}
