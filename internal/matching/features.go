package matching

import (
	"slices"
	"strings"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func UniqueInterests(values []domain.Interest) []domain.Interest {
	seen := make(map[string]struct{}, len(values))
	result := make([]domain.Interest, 0, len(values))
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(string(value)))
		if normalized == "" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, domain.Interest(normalized))
	}
	slices.Sort(result)
	return result
}
