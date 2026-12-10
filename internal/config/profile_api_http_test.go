package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadProfileAPIHTTPDefaults(t *testing.T) {
	for _, key := range []string{
		"PROFILE_API_ADDR",
		"PROFILE_API_READ_HEADER_TIMEOUT",
		"PROFILE_API_READ_TIMEOUT",
		"PROFILE_API_WRITE_TIMEOUT",
		"PROFILE_API_IDLE_TIMEOUT",
		"PROFILE_API_SHUTDOWN_TIMEOUT",
	} {
		t.Setenv(key, "")
	}

	got, err := LoadProfileAPIHTTP()
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}

	want := HTTPConfig{
		Address:           "127.0.0.1:8081",
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		ShutdownTimeout:   10 * time.Second,
	}
	if got != want {
		t.Fatalf("defaults: got %+v, want %+v", got, want)
	}
}

func TestLoadProfileAPIHTTPOverrides(t *testing.T) {
	t.Setenv("PROFILE_API_ADDR", "127.0.0.1:18081")
	t.Setenv("PROFILE_API_READ_HEADER_TIMEOUT", "750ms")
	t.Setenv("PROFILE_API_READ_TIMEOUT", "3s")
	t.Setenv("PROFILE_API_WRITE_TIMEOUT", "4s")
	t.Setenv("PROFILE_API_IDLE_TIMEOUT", "1m")
	t.Setenv("PROFILE_API_SHUTDOWN_TIMEOUT", "2500ms")

	got, err := LoadProfileAPIHTTP()
	if err != nil {
		t.Fatalf("load overrides: %v", err)
	}
	if got != (HTTPConfig{
		Address:           "127.0.0.1:18081",
		ReadHeaderTimeout: 750 * time.Millisecond,
		ReadTimeout:       3 * time.Second,
		WriteTimeout:      4 * time.Second,
		IdleTimeout:       time.Minute,
		ShutdownTimeout:   2500 * time.Millisecond,
	}) {
		t.Fatalf("wrong Profile API settings: %+v", got)
	}
}

func TestLoadProfileAPIHTTPRejectsInvalid(t *testing.T) {
	for _, tc := range []struct {
		key, value string
	}{
		{"PROFILE_API_ADDR", " "},
		{"PROFILE_API_READ_HEADER_TIMEOUT", "0s"},
		{"PROFILE_API_READ_TIMEOUT", "-1s"},
		{"PROFILE_API_WRITE_TIMEOUT", "oops"},
		{"PROFILE_API_IDLE_TIMEOUT", "0s"},
		{"PROFILE_API_SHUTDOWN_TIMEOUT", "-5ms"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			_, err := LoadProfileAPIHTTP()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("setting %s=%q: expected named error, got %v",
					tc.key, tc.value, err)
			}
		})
	}
}
