package matching

import (
	"reflect"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func TestUniqueInterests(t *testing.T) {
	input := []domain.Interest{" Music ", "go", "GO", "", "  ", "music", "Chess"}
	got := UniqueInterests(input)
	want := []domain.Interest{"chess", "go", "music"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UniqueInterests = %#v, want %#v", got, want)
	}
	wantInput := []domain.Interest{" Music ", "go", "GO", "", "  ", "music", "Chess"}
	if !reflect.DeepEqual(input, wantInput) {
		t.Fatalf("input mutated: %#v", input)
	}
}

func TestUniqueInterestsEmpty(t *testing.T) {
	if got := UniqueInterests(nil); len(got) != 0 {
		t.Fatalf("UniqueInterests(nil) = %#v, want empty", got)
	}
	if got := UniqueInterests([]domain.Interest{" ", ""}); len(got) != 0 {
		t.Fatalf("UniqueInterests(blank) = %#v, want empty", got)
	}
}
