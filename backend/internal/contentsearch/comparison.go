package contentsearch

import (
	"math"
	"sort"
)

// The local ranker only evaluates a bounded subset for each comparison side.
const unscoredFacet = -1000.0

// For a two-part comparison, choose the best *distinct* pair of recordings.
// The strongest passage weighs most; a second passage breaks ties between an
// isolated mention and a recording where that subject was actually discussed.
func pairedFacetPassages(scores [][]float64, pool []candidate, anchor uint) [][]int {
	if len(scores) != 2 || len(scores[0]) != len(pool) || len(scores[1]) != len(pool) {
		return nil
	}
	type side struct {
		indices []int
		score   float64
	}
	sides := [2]map[uint]side{}
	for n, facet := range scores {
		episodes := make(map[uint]side)
		for i, candidate := range pool {
			if facet[i] == unscoredFacet {
				continue
			}
			ep := candidate.row.EpisodeID
			group := episodes[ep]
			group.indices = append(group.indices, i)
			episodes[ep] = group
		}
		for ep, group := range episodes {
			sort.SliceStable(group.indices, func(i, j int) bool {
				return facet[group.indices[i]] > facet[group.indices[j]]
			})
			best := group.indices[0]
			second := group.indices[min(1, len(group.indices)-1)]
			group.score = .8*facet[best] + .2*facet[second]
			episodes[ep] = group
		}
		sides[n] = episodes
	}
	best := math.Inf(-1)
	var left, right uint
	for a, first := range sides[0] {
		for b, second := range sides[1] {
			if a == b {
				continue
			}
			value := first.score + second.score
			if a == anchor || b == anchor {
				value += .25
			}
			if value > best || value == best && (a < left || a == left && b < right) {
				best, left, right = value, a, b
			}
		}
	}
	if math.IsInf(best, -1) {
		return nil
	}
	return [][]int{sides[0][left].indices, sides[1][right].indices}
}

// Nominate passages per question facet within the recordings it describes.
// Episode titles guide retrieval. Only a speaker's original passage is evidence.
func comparisonEpisodeRanks(rows []searchRow, reply semanticReply, hashes map[uint]string) map[uint]int {
	if len(reply.Facets) == 0 || len(reply.Facets) != len(reply.FacetKeys) {
		return nil
	}
	type location struct{ id, episode uint }
	locations := make(map[string][]location)
	titleTerms := make(map[uint][]string)
	frequency := make(map[string]int)
	for _, row := range rows {
		hash := hashes[row.ID]
		locations[hash] = append(locations[hash], location{row.ID, row.EpisodeID})
		if _, seen := titleTerms[row.EpisodeID]; !seen {
			terms := tokenize(row.episodeTitle)
			titleTerms[row.EpisodeID] = terms
			for _, t := range terms {
				frequency[t]++
			}
		}
	}
	out := make(map[uint]int)
	for n, facet := range reply.Facets {
		words := map[string]bool{}
		for _, word := range tokenize(facet) {
			words[word] = true
		}
		byEpisode := make(map[uint][]uint)
		scores := make(map[uint]float64)
		for rank, key := range reply.FacetKeys[n] {
			for _, loc := range locations[key] {
				if len(byEpisode[loc.episode]) >= 6 {
					continue
				}
				if len(byEpisode[loc.episode]) == 0 {
					scores[loc.episode] = 1 / (1 + float64(rank)/10)
					var titleScore float64
					for _, word := range titleTerms[loc.episode] {
						if words[word] {
							titleScore += math.Log(float64(len(titleTerms)+1) / float64(1+frequency[word]))
						}
					}
					scores[loc.episode] += math.Min(1.4, .36*titleScore)
				}
				byEpisode[loc.episode] = append(byEpisode[loc.episode], loc.id)
			}
		}
		episodes := make([]uint, 0, len(scores))
		for id := range scores {
			episodes = append(episodes, id)
		}
		sort.Slice(episodes, func(i, j int) bool {
			a, b := episodes[i], episodes[j]
			if scores[a] == scores[b] {
				return a < b
			}
			return scores[a] > scores[b]
		})
		for _, episode := range episodes[:min(2, len(episodes))] {
			for i, id := range byEpisode[episode] {
				if old := out[id]; old == 0 || i+1 < old {
					out[id] = i + 1
				}
			}
		}
	}
	return out
}
