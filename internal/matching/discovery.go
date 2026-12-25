package matching

import (
	"slices"
	"sort"
	"strings"

	"github.com/lasofiko/LinkUp/internal/domain"
)

// CandidateScore defines one ordering for local discovery and gRPC ranking.
type CandidateScore struct {
	ID     int64
	Shared int
	union  int
}

// ScoreCandidate compares two sets of normalized, unique interests.
func ScoreCandidate(id int64, target, interests map[string]struct{}) CandidateScore {
	shared := 0
	for interest := range interests {
		if _, ok := target[interest]; ok {
			shared++
		}
	}
	return CandidateScore{ID: id, Shared: shared, union: len(target) + len(interests) - shared}
}

func (a CandidateScore) Before(b CandidateScore) bool {
	if a.Shared != b.Shared {
		return a.Shared > b.Shared
	}
	// Compare Jaccard fractions without rounding. Empty sets tie on zero overlap.
	if left, right := a.Shared*b.union, b.Shared*a.union; left != right {
		return left > right
	}
	return a.ID < b.ID
}

func MatchCandidates(target domain.Profile, candidates []domain.Profile) []domain.Profile {
	result := []domain.Profile{}
	targetCity := normalize(target.City)
	targetInterests := interestSet(target.Interests)
	if targetCity == "" || len(targetInterests) == 0 {
		return result
	}

	type scored struct {
		profile domain.Profile
		score   CandidateScore
	}
	found := make([]scored, 0, len(candidates))
	for _, c := range candidates {
		if c.UserID == target.UserID || !c.Available || normalize(c.City) != targetCity {
			continue
		}
		score := ScoreCandidate(int64(c.UserID), targetInterests, interestSet(c.Interests))
		if score.Shared > 0 {
			found = append(found, scored{profile: c, score: score})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		return found[i].score.Before(found[j].score)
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
