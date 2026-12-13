package matching

import (
	"slices"
	"sort"
	"strings"

	"github.com/lasofiko/LinkUp/internal/domain"
)

// MatchCandidates filters product-eligible profiles and applies the same deterministic
// ordering as remote ranking: common interests, Jaccard fraction, user ID.
func MatchCandidates(target domain.Profile, candidates []domain.Profile) []domain.Profile {
	result := []domain.Profile{}
	targetCity := normalize(target.City)
	targetInterests := interestSet(target.Interests)
	if targetCity == "" || len(targetInterests) == 0 {
		return result
	}

	type scored struct {
		profile       domain.Profile
		shared, union int
	}
	found := make([]scored, 0, len(candidates))
	for _, c := range candidates {
		if c.UserID == target.UserID || !c.Available || normalize(c.City) != targetCity {
			continue
		}
		other := interestSet(c.Interests)
		shared := 0
		for interest := range other {
			if _, ok := targetInterests[interest]; ok {
				shared++
			}
		}
		if shared == 0 {
			continue
		}
		found = append(found, scored{profile: c, shared: shared, union: len(targetInterests) + len(other) - shared})
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.shared != b.shared {
			return a.shared > b.shared
		}
		if a.shared*b.union != b.shared*a.union {
			return a.shared*b.union > b.shared*a.union
		}
		return a.profile.UserID < b.profile.UserID
	})
	for _, f := range found {
		p := f.profile
		p.Interests = slices.Clone(f.profile.Interests)
		result = append(result, p)
	}
	return result
}

func normalize(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
func interestSet(list []domain.Interest) map[string]struct{} {
	set := make(map[string]struct{}, len(list))
	for _, s := range list {
		if n := normalize(string(s)); n != "" {
			set[n] = struct{}{}
		}
	}
	return set
}
func countShared(target map[string]struct{}, other []domain.Interest) int {
	count := 0
	for interest := range interestSet(other) {
		if _, ok := target[interest]; ok {
			count++
		}
	}
	return count
}
