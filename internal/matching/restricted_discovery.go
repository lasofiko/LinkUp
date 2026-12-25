package matching

import (
	"slices"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func FilterRestrictedCandidates(
	currentUserID int,
	candidates []domain.Profile,
	excluded map[int]struct{},
) []domain.Profile {
	result := make([]domain.Profile, 0, len(candidates))

	for _, candidate := range candidates {
		if candidate.UserID == currentUserID || !candidate.Available {
			continue
		}

		if _, found := excluded[candidate.UserID]; found {
			continue
		}

		candidate.Interests = slices.Clone(candidate.Interests)
		result = append(result, candidate)
	}

	return result
}
