package contentsearch

import (
	"math"
	"sort"
	"strings"
)

// A dictionary gloss only contributes when its English word actually occurs
// among the authorized speaker's passages. Separate Chinese concepts must
// match before this channel can reserve a final slot.
type bilingualMatch struct {
	id       uint
	concepts int
	score    float64
}

func englishStem(word string) string {
	for _, c := range word {
		if c < 'a' || c > 'z' {
			return ""
		}
	}
	for _, suffix := range []string{"ing", "ed", "es", "s", "e"} {
		if len(word) > len(suffix)+3 && strings.HasSuffix(word, suffix) {
			return strings.TrimSuffix(word, suffix)
		}
	}
	return word
}

func bilingualMatches(rows []searchRow, glosses map[string][]string) ([]bilingualMatch, map[string][]string) {
	concepts := map[string][]string{}
	for cn, terms := range glosses {
		added := map[string]bool{}
		for _, term := range terms {
			stem := englishStem(term)
			if stem != "" && !added[stem] {
				concepts[stem] = append(concepts[stem], cn)
				added[stem] = true
			}
		}
	}
	if len(concepts) == 0 {
		return nil, nil
	}
	present := map[string]int{}
	forms := map[string]map[string]int{}
	perRow := make(map[uint][]string)
	for _, r := range rows {
		seen := map[string]bool{}
		for _, word := range strings.Fields(r.Tokens) {
			stem := englishStem(word)
			if len(concepts[stem]) == 0 || seen[stem] {
				continue
			}
			seen[stem] = true
			present[stem]++
			perRow[r.ID] = append(perRow[r.ID], stem)
			if forms[stem] == nil {
				forms[stem] = map[string]int{}
			}
			forms[stem][word]++
		}
	}
	aliases := map[string][]string{}
	for stem, terms := range concepts {
		if present[stem] == 0 || present[stem]*5 >= len(rows) {
			delete(concepts, stem)
			continue
		}
		best := ""
		count := 0
		for word, n := range forms[stem] {
			if n > count || n == count && word < best {
				best = word
				count = n
			}
		}
		for _, cn := range terms {
			aliases[cn] = append(aliases[cn], best)
		}
	}
	for _, terms := range aliases {
		sort.Strings(terms)
	}
	var matches []bilingualMatch
	for id, stems := range perRow {
		contributions := map[string]float64{}
		matchedStems := 0
		for _, stem := range stems {
			if len(concepts[stem]) == 0 {
				continue
			}
			matchedStems++
			weight := math.Log((float64(len(rows)) + 1) / (float64(present[stem]) + 1))
			for _, cn := range concepts[stem] {
				if weight > contributions[cn] {
					contributions[cn] = weight
				}
			}
		}
		if len(contributions) == 0 {
			continue
		}
		weights := make([]float64, 0, len(contributions))
		for _, v := range contributions {
			weights = append(weights, v)
		}
		sort.Sort(sort.Reverse(sort.Float64Slice(weights)))
		distinct := min(matchedStems, len(weights))
		var total float64
		for _, weight := range weights[:distinct] {
			total += weight
		}
		matches = append(matches, bilingualMatch{id: id, concepts: distinct, score: total})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].concepts != matches[j].concepts {
			return matches[i].concepts > matches[j].concepts
		}
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].id < matches[j].id
	})
	return matches, aliases
}
