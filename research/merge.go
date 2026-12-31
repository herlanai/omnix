package research

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Merge combines 2..6 search rounds into one citable collection. A source
// can receive a different ID. Use only the IDs in the returned collection.
// URLs retain their first-seen order. The richer excerpt wins on duplicates.
// Collection time is the most recent input time, not an implicit new search.
func Merge(rounds ...Evidence) (Evidence, error) {
	if len(rounds) < 2 || len(rounds) > 6 {
		return Evidence{}, errors.New("research: expected 2..6 evidence files")
	}
	var out Evidence
	positions := map[string]int{}
	covered := map[string]bool{}
	for _, round := range rounds {
		if len(round.Sources) == 0 {
			return Evidence{}, ErrNoEvidence
		}
		if round.Collected.After(out.Collected) {
			out.Collected = round.Collected
		}
		for _, q := range round.Queries {
			if strings.TrimSpace(q) == "" {
				return Evidence{}, errors.New("research: invalid query")
			}
			if !slices.Contains(out.Queries, q) {
				out.Queries = append(out.Queries, q)
			}
		}
		for _, v := range round.Sources {
			key, err := canonical(v.URL)
			if err != nil {
				return Evidence{}, err
			}
			if strings.TrimSpace(v.Title) == "" || len(v.Queries) == 0 {
				return Evidence{}, errors.New("research: missing title or source attribution")
			}
			i, exists := positions[key]
			if !exists {
				if len(out.Sources) >= 30 {
					return Evidence{}, errors.New("research: more than 30 distinct sources, select source IDs to merge")
				}
				i = len(out.Sources)
				positions[key] = i
				out.Sources = append(out.Sources, Source{ID: fmt.Sprintf("S%d", i+1), Document: v.Document, Expanded: v.Expanded})
			}
			item := &out.Sources[i]
			if (v.Expanded && !item.Expanded) || (v.Expanded == item.Expanded && len(v.Excerpt) > len(item.Excerpt)) {
				item.Document, item.Expanded = v.Document, v.Expanded
			}
			for _, q := range v.Queries {
				if !slices.Contains(round.Queries, q) {
					return Evidence{}, errors.New("research: unrecognized query attribution")
				}
				if !slices.Contains(item.Queries, q) {
					item.Queries = append(item.Queries, q)
				}
				covered[q] = true
			}
		}
	}
	if len(out.Queries) > 60 {
		return Evidence{}, errors.New("research: too many combined queries")
	}
	for _, q := range out.Queries {
		if !covered[q] {
			out.Uncovered = append(out.Uncovered, q)
		}
	}
	return out, nil
}
