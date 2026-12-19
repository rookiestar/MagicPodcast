package contentsearch

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"magicpodcast/internal/models"
)

// ComparisonCorpus contains only current utterances approved for the target
// person in the caller's scope. Episode hints influence ordering, never access.
type ComparisonCorpus struct {
	initialEpisodes []uint
	documents       []Hit
	personID        uint
}

// ComparisonLocation supplies episode routing metadata without exposing quoted
// text, adjacent speakers, or an editable list of authorized source documents.
type ComparisonLocation struct {
	EpisodeID                   uint
	EpisodeTitle, SourceVersion string
	StartMS                     int64
	FragmentOrder               int
}

func (c ComparisonCorpus) Locations() []ComparisonLocation {
	out := make([]ComparisonLocation, len(c.documents))
	for i, h := range c.documents {
		out[i] = ComparisonLocation{h.EpisodeID, h.EpisodeTitle, h.SourceVersion, h.StartMS, h.FragmentOrder}
	}
	return out
}

// WithInitialEpisodes preserves at most two leads from the initial pass.
// These hints never add documents or change the person's authorized scope.
func (c ComparisonCorpus) WithInitialEpisodes(initial []Hit) ComparisonCorpus {
	c.initialEpisodes = nil
	for _, h := range initial {
		if h.EpisodeID == 0 || len(c.initialEpisodes) > 0 && c.initialEpisodes[0] == h.EpisodeID {
			continue
		}
		c.initialEpisodes = append(c.initialEpisodes, h.EpisodeID)
		if len(c.initialEpisodes) == 2 {
			break
		}
	}
	return c
}

type ComparisonSide struct {
	Episode uint   `json:"episode"`
	Query   string `json:"query"`
}

func (s *Service) ComparisonCorpus(ctx context.Context, person uint, scope Scope) (ComparisonCorpus, error) {
	if person == 0 || len(scope.EpisodeIDs) == 0 {
		return ComparisonCorpus{}, nil
	}
	var rows []models.ContentSearchFragment
	q := inEpisodes(s.currentFragments(ctx), uniqueUint(scope.EpisodeIDs)).Where("person_id=? AND source_kind=?", person, SourceTranscript).Where(reliableAttributionSQL)
	if err := q.Find(&rows).Error; err != nil {
		return ComparisonCorpus{}, err
	}
	// Match the same stable string locator used by citation export and evaluation.
	type entry struct {
		locator   string
		candidate candidate
	}
	entries := make([]entry, 0, len(rows))
	for _, r := range rows {
		entries = append(entries, entry{fmt.Sprintf("%d/%s/%d", r.EpisodeID, r.SourceVersion, r.FragmentOrder), candidate{row: r}})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].locator < entries[j].locator })
	ordered := make([]candidate, len(entries))
	for i, v := range entries {
		ordered[i] = v.candidate
	}
	hits, err := s.loadHits(ctx, ordered)
	return ComparisonCorpus{documents: hits, personID: person}, err
}

func (s *Service) ComparisonSources(ctx context.Context, corpus ComparisonCorpus, sides []ComparisonSide) ([][]Hit, error) {
	type passage struct {
		Episode uint   `json:"episode"`
		Text    string `json:"text"`
		Title   string `json:"title"`
	}
	if corpus.personID == 0 || len(corpus.documents) == 0 || len(sides) == 0 || len(sides) > 2 {
		return nil, ErrInvalidRequest
	}
	// The request carries locators only (episode, version, order, title):
	// the authorized set is decided here, and the local worker reads the
	// matching utterances from the read-only library itself. Utterance text
	// never scales the request payload past the local size limit.
	type locator struct {
		Episode       uint   `json:"episode"`
		SourceVersion string `json:"source_version"`
		FragmentOrder int    `json:"fragment_order"`
		Title         string `json:"title"`
	}
	docs := make([]locator, len(corpus.documents))
	for i, h := range corpus.documents {
		docs[i] = locator{h.EpisodeID, h.SourceVersion, h.FragmentOrder, h.EpisodeTitle}
	}
	var response struct {
		Orders [][]int `json:"orders"`
		Error  string  `json:"error"`
	}
	err := localSearchRPC(ctx, s.semanticSocket, 9*time.Second, map[string]any{"op": "comparison_sources", "passages": docs, "sides": sides, "initial_episodes": corpus.initialEpisodes}, func(d *json.Decoder) error { return d.Decode(&response) })
	if err != nil {
		return nil, err
	}
	switch response.Error {
	case "":
	case "request_too_large":
		return nil, ErrComparisonOversized
	case "invalid_request":
		return nil, ErrComparisonInvalid
	case "comparison_index_incomplete":
		return nil, ErrComparisonIncomplete
	case "ranker_busy":
		return nil, ErrRankerBusy
	default:
		return nil, ErrSearchFailed
	}
	if len(response.Orders) != len(sides) {
		return nil, ErrSearchFailed
	}
	result := make([][]Hit, len(sides))
	for side, order := range response.Orders {
		if len(order) == 0 || len(order) > 20 {
			return nil, ErrSearchFailed
		}
		seen := map[int]bool{}
		for _, n := range order {
			if n < 0 || n >= len(docs) || seen[n] {
				return nil, ErrSearchFailed
			}
			seen[n] = true
			result[side] = append(result[side], corpus.documents[n])
		}
	}
	return result, nil
}
