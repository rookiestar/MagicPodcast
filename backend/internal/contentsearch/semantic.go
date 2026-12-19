package contentsearch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"magicpodcast/internal/models"
)

type RetrievalMode string

const (
	Lexical RetrievalMode = "lexical"
	Vector  RetrievalMode = "vector"
	Hybrid  RetrievalMode = "hybrid"
)

type searchRow struct {
	models.ContentSearchFragment
	ReliableAttribution bool
	episodeTitle        string
}

type candidate struct {
	bilingualRank     int
	bilingualConcepts int
	row               models.ContentSearchFragment
	score             float64
	facetRank         int
	facetRanks        [2]int
	episodeFacetRank  int
	vectorRank        int
	lexicalRank       int
}

type semanticReply struct {
	ShortlistReranker bool                `json:"shortlist_reranker"`
	Glosses           map[string][]string `json:"glosses"`
	FacetKeys         [][]string          `json:"facet_keys"`
	Facets            []string            `json:"facets"`
	Reranker          bool                `json:"reranker"`
	Generation        string              `json:"generation"`
	Scores            map[string]float64  `json:"scores"`
	Error             string              `json:"error"`
}

func defaultSemanticSocket() string {
	if socket, ok := os.LookupEnv("MAGICPODCAST_PERSONA_VECTOR_SOCKET"); ok {
		return socket
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "magicpodcast", "persona-index", "current.sock")
}

func hashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func localSearchRPC(ctx context.Context, socket string, timeout time.Duration, request any, read func(*json.Decoder) error) (err error) {
	if socket == "" {
		return fmt.Errorf("local semantic search disabled")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer func() {
		// Closing the socket may wake I/O before it reports the deadline.
		if contextErr := ctx.Err(); err != nil && contextErr != nil {
			err = contextErr
		}
	}()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return err
	}
	return read(json.NewDecoder(conn))
}

func semanticScores(ctx context.Context, socket, query string, keys []string, compare bool) (semanticReply, error) {
	var reply semanticReply
	err := localSearchRPC(ctx, socket, 2*time.Second, map[string]any{"op": "rank", "query": query, "keys": keys, "compare": compare}, func(decoder *json.Decoder) error { return decoder.Decode(&reply) })
	if err == nil && (reply.Error != "" || reply.Generation == "" || reply.Scores == nil) {
		err = fmt.Errorf("local vector index unavailable")
	}
	return reply, err
}

// A slow encoder must not hold back a usable lexical quotation. The caller
// publishes it on the request goroutine so authorization and cancellation use
// the same boundary as the final response.
func awaitSemantic(ctx context.Context, fetch func(context.Context) semanticReply, preview func() error) (semanticReply, error) {
	if preview == nil {
		return fetch(ctx), ctx.Err()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan semanticReply, 1)
	go func() { done <- fetch(ctx) }()
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case reply := <-done:
			return reply, ctx.Err()
		case <-ctx.Done():
			return semanticReply{}, ctx.Err()
		case <-timer.C:
			if err := preview(); err != nil {
				return semanticReply{}, err
			}
		}
	}
}

// rankPayload builds the rerank request. The question and the reader's
// selection travel in separate fields: a long selection must not crowd the
// candidate passages out of the worker's model input.
func rankPayload(request Request, docs []string, aliases map[string][]string, hints [2][]int) map[string]any {
	return map[string]any{"op": "rerank", "query": request.Query, "query_context": request.QueryContext, "compare": request.CompareEpisodes, "passages": docs, "aliases": aliases, "facet_indices": hints}
}

func rankCandidates(ctx context.Context, rows []searchRow, request Request, socket string, coverage *Coverage, preview func(candidate) error) ([]candidate, error) {
	// Retrieval keeps the merged text (the selection is understanding context
	// and may carry recall terms); ranking and prompts keep them separate.
	query := strings.TrimSpace(strings.Join([]string{request.Query, request.QueryContext}, "\n"))
	tokens := tokenize(query)
	phrases := quotedPhrases(query)
	lexical := make([]candidate, 0, len(rows))
	semantic := make([]candidate, 0, len(rows))
	weights := map[string]float64{}
	for _, t := range tokens {
		weights[t] = 0
	}
	if request.Mode != "" {
		for _, r := range rows {
			for _, t := range strings.Fields(r.Tokens) {
				if _, ok := weights[t]; ok {
					weights[t]++
				}
			}
		}
		for t, df := range weights {
			weights[t] = math.Log1p((float64(len(rows)) - df + .5) / (df + .5))
		}
	}
	keys := make([]string, 0, len(rows))
	hashes := map[uint]string{}
	titleBoost := map[uint]float64{}
	for _, r := range rows {
		if request.CompareEpisodes && r.episodeTitle != "" {
			if _, seen := titleBoost[r.EpisodeID]; !seen {
				terms := tokenize(r.episodeTitle)
				var match float64
				for _, token := range terms {
					match += weights[token]
				}
				titleBoost[r.EpisodeID] = math.Min(.22, .018*match)
			}
		}
		row := r.ContentSearchFragment
		if !r.ReliableAttribution && row.PersonID != nil {
			row.PersonID = nil
			row.AttributionStatus = "pending"
		}
		if request.Mode == Hybrid || request.Mode == Vector {
			if row.SourceKind == SourceTranscript {
				key := hashText(row.Text)
				hashes[row.ID] = key
				keys = append(keys, key)
				semantic = append(semantic, candidate{row: row})
			}
		}
		words := strings.Fields(row.Tokens)
		score := float64(overlapScore(tokens, words))
		if request.Mode != "" {
			score = 0
			for _, w := range words {
				score += weights[w]
			}
			// Long segments can match incidental terms. Apply a bounded length correction.
			score /= 1 + .10*math.Log1p(float64(len(words)))
			for _, phrase := range phrases {
				if strings.Contains(strings.ToLower(row.Text), strings.ToLower(phrase)) {
					score += 12
				}
			}
		}
		if strings.Contains(row.Text, query) {
			if request.Mode != "" {
				score += 12
			} else if score == 0 {
				score = 1
			}
		}
		if score > 0 {
			lexical = append(lexical, candidate{row: row, score: score})
		}
	}
	sortCandidates(lexical)
	if request.Mode != Hybrid && request.Mode != Vector {
		return lexical, nil
	}
	var slowPreview func() error
	if request.Mode == Hybrid && len(lexical) > 0 && preview != nil {
		if canPreviewAnchoredTranscript(request, lexical, tokens) {
			if err := preview(lexical[0]); err != nil {
				return nil, err
			}
		} else {
			slowPreview = func() error { return preview(lexical[0]) }
		}
	}
	reply, err := awaitSemantic(ctx, func(fetchCtx context.Context) semanticReply {
		result, err := semanticScores(fetchCtx, socket, query, keys, request.CompareEpisodes)
		if err != nil {
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				return semanticReply{Error: "timeout"}
			}
			return semanticReply{Error: "unavailable"}
		}
		return result
	}, slowPreview)
	if err != nil {
		return nil, err
	}
	if reply.Error != "" {
		coverage.SemanticFailure = reply.Error
		coverage.Semantic = "unavailable"
		if request.Mode == Vector {
			return nil, nil
		}
		return lexical, nil
	}
	coverage.Semantic = "ready"
	coverage.rerankerReady = reply.Reranker
	coverage.CanRefineComparison = reply.ShortlistReranker
	indexed := semantic[:0]
	for _, r := range semantic {
		score, ok := reply.Scores[hashes[r.row.ID]]
		if !ok {
			coverage.Semantic = "partial"
			continue
		}
		r.score = score
		indexed = append(indexed, r)
	}
	if len(semantic) > 0 && len(indexed) == 0 {
		coverage.Semantic = "not_ready"
		coverage.rerankerReady = false
		if request.Mode == Vector {
			coverage.Complete = false
			coverage.Reason = CoverageIndexNotReady
		}
	}
	sortCandidates(indexed)
	if request.Mode == Vector {
		return indexed, nil
	}
	// Reciprocal ranks are comparable across channels; cosine and token scores are not.
	fused := map[uint]candidate{}
	for channelIndex, channel := range [][]candidate{lexical, indexed} {
		for i, hit := range channel {
			c := fused[hit.row.ID]
			c.row = hit.row
			if channelIndex == 0 {
				c.lexicalRank = i + 1
			} else {
				c.vectorRank = i + 1
			}
			c.score += 1 / (12 + float64(i+1))
			fused[c.row.ID] = c
		}
	}
	matches, aliases := bilingualMatches(rows, reply.Glosses)
	coverage.aliases = aliases
	for i, m := range matches[:min(12, len(matches))] {
		c, ok := fused[m.id]
		if !ok {
			continue
		}
		c.bilingualRank = i + 1
		c.bilingualConcepts = m.concepts
		weight := .5
		if m.concepts >= 2 {
			weight = 1.0
		}
		c.score += weight / (12 + float64(i+1))
		fused[m.id] = c
	}
	bestFacet := make(map[string]int)
	facetRanks := make(map[string][2]int)
	for n, keys := range reply.FacetKeys {
		for i, key := range keys {
			if old := bestFacet[key]; old == 0 || i+1 < old {
				bestFacet[key] = i + 1
			}
			if n < 2 {
				ranks := facetRanks[key]
				ranks[n] = i + 1
				facetRanks[key] = ranks
			}
		}
	}
	episodeRanks := comparisonEpisodeRanks(rows, reply, hashes)
	out := make([]candidate, 0, len(fused))
	for _, c := range fused {
		c.facetRank = bestFacet[hashes[c.row.ID]]
		c.facetRanks = facetRanks[hashes[c.row.ID]]
		c.episodeFacetRank = episodeRanks[c.row.ID]
		c.score *= 1 + titleBoost[c.row.EpisodeID]
		if request.AnchorEpisodeID != 0 && c.row.EpisodeID == request.AnchorEpisodeID && !request.CompareEpisodes {
			c.score *= 1.10
		}
		out = append(out, c)
	}
	sortCandidates(out)
	return out, nil
}

// Preview a clear keyword lead from the current episode while semantic
// ranking is still pending. The caller verifies the passage before it is
// published. This does not change the passages or order used for the answer.
func canPreviewAnchoredTranscript(request Request, lexical []candidate, tokens []string) bool {
	if request.CompareEpisodes || request.QueryContext != "" || request.AnchorEpisodeID == 0 ||
		request.Filter.PersonID == nil || request.Filter.SourceKind != SourceTranscript {
		return false
	}
	top := lexical[0]
	if top.row.EpisodeID != request.AnchorEpisodeID || top.row.PersonID == nil ||
		*top.row.PersonID != *request.Filter.PersonID || top.row.AttributionStatus != "confirmed" {
		return false
	}
	if len(lexical) == 1 {
		return true
	}
	// More than one match calls for at least two matching tokens and a
	// lead in lexical score. The usual date tie-break cannot qualify.
	return top.score > lexical[1].score && overlapScore(tokens, strings.Fields(top.row.Tokens)) >= 4
}

func sortCandidates(items []candidate) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if !a.row.PublishedAt.Equal(b.row.PublishedAt) {
			return a.row.PublishedAt.After(b.row.PublishedAt)
		}
		if a.row.EpisodeID != b.row.EpisodeID {
			return a.row.EpisodeID < b.row.EpisodeID
		}
		if a.row.SourceKind != b.row.SourceKind {
			return a.row.SourceKind < b.row.SourceKind
		}
		return a.row.FragmentOrder < b.row.FragmentOrder
	})
}

func quotedPhrases(query string) []string {
	var output []string
	for _, pair := range [][2]string{{"「", "」"}, {"“", "”"}, {"\"", "\""}} {
		_, tail, ok := strings.Cut(query, pair[0])
		if ok {
			if phrase, _, found := strings.Cut(tail, pair[1]); found && utf8.RuneCountInString(phrase) >= 2 {
				output = append(output, phrase)
			}
		}
	}
	return output
}

// Present at least one relevant passage from the open episode and a different
// recording for comparative questions. Repeated identical text cannot supply a
// second viewpoint. The remaining slots retain their relevance ordering.
func comparisonCandidates(ranked []candidate, limit int, anchor uint) []candidate {
	if limit < 2 || len(ranked) < 2 {
		return ranked
	}
	out := make([]candidate, 0, len(ranked))
	texts := make(map[string]struct{})
	for _, hit := range ranked {
		text := strings.TrimSpace(hit.row.Text)
		if _, seen := texts[text]; seen {
			continue
		}
		texts[text] = struct{}{}
		out = append(out, hit)
	}
	if len(out) < 2 {
		return out
	}
	first := out[0].row.EpisodeID
	bestOther := -1
	for i := 1; i < len(out); i++ {
		if out[i].row.EpisodeID == first {
			continue
		}
		if bestOther < 0 {
			bestOther = i
		}
		if first == anchor || anchor == 0 || out[i].row.EpisodeID == anchor {
			bestOther = i
			break
		}
	}
	if bestOther > 1 {
		other := out[bestOther]
		copy(out[2:bestOther+1], out[1:bestOther])
		out[1] = other
	}
	return out
}

func rerankingPool(items []candidate, anchor uint, compare bool) []candidate {
	capacity := 64
	if compare {
		capacity = 192
	}
	out := make([]candidate, 0, min(capacity, len(items)))
	seen := make(map[uint]bool)
	byEpisode := make(map[uint]int)
	add := func(c candidate) {
		if len(out) < cap(out) && !seen[c.row.ID] {
			seen[c.row.ID] = true
			byEpisode[c.row.EpisodeID]++
			out = append(out, c)
		}
	}
	for _, c := range items[:min(24, len(items))] {
		add(c)
	}
	if compare {
		// A passage can be the best answer to a facet within the named
		// episode even if many other recordings use similar language.
		for rank := 1; rank <= 6; rank++ {
			for _, c := range items {
				if c.episodeFacetRank == rank {
					add(c)
				}
			}
		}
		// Reserve candidates for each comparison subject before nominations
		// for the whole question can consume the passage evaluation budget.
		for rank := 1; rank <= 40; rank++ {
			for _, c := range items {
				if c.facetRank == rank {
					add(c)
				}
			}
		}
	}
	// The union admits strong semantic hits even when the original and
	// paraphrase share no words. Full-query fusion alone can hide either arm.
	for _, c := range items {
		if (c.bilingualRank > 0 && c.bilingualRank <= 8) || (c.vectorRank > 0 && c.vectorRank <= 32) || (c.lexicalRank > 0 && c.lexicalRank <= 14) {
			add(c)
		}
	}
	if compare {
		for _, c := range items {
			quota := 4
			if c.row.EpisodeID == anchor {
				quota = 12
			}
			if byEpisode[c.row.EpisodeID] < quota {
				add(c)
			}
		}
		for _, c := range items {
			if c.vectorRank > 0 && c.vectorRank <= 110 {
				add(c)
			}
		}
	}
	for _, c := range items {
		if len(out) == cap(out) {
			break
		}
		add(c)
	}
	return out
}

func rerankPassages(ctx context.Context, socket string, request Request, hits []Hit, pool []candidate, aliases map[string][]string, preview func(int) error) ([]int, error) {
	docs := make([]string, len(hits))
	for i, h := range hits {
		docs[i] = h.Text
		if request.CompareEpisodes {
			docs[i] += " 《" + h.EpisodeTitle + "》"
		}
	}
	type rankFrame struct {
		PreviewIndex *int        `json:"preview_index"`
		Scores       []float64   `json:"scores"`
		RefinedOrder []int       `json:"refined_order"`
		Facets       [][]float64 `json:"facets"`
		Error        string      `json:"error"`
	}
	var hints [2][]int
	for n := range hints {
		for i, c := range pool {
			if rank := c.facetRanks[n]; rank > 0 && rank <= 40 {
				hints[n] = append(hints[n], i)
			}
		}
	}
	payload := rankPayload(request, docs, aliases, hints)
	if !request.CompareEpisodes {
		var semantic []int
		for i, c := range pool {
			if c.vectorRank > 0 {
				semantic = append(semantic, i)
			}
		}
		sort.SliceStable(semantic, func(i, j int) bool { return pool[semantic[i]].vectorRank < pool[semantic[j]].vectorRank })
		payload["semantic_indices"] = semantic[:min(12, len(semantic))]
	}
	payload["stream_previews"] = preview != nil
	var reply rankFrame
	err := localSearchRPC(ctx, socket, 10*time.Second, payload, func(decoder *json.Decoder) error {
		// Older workers send a single final frame. A newer worker may send
		// one authorized candidate before it finishes scoring the rest.
		if err := decoder.Decode(&reply); err != nil {
			return err
		}
		if reply.PreviewIndex == nil {
			return nil
		}
		i := *reply.PreviewIndex
		if preview == nil || i < 0 || i >= len(hits) {
			return fmt.Errorf("invalid local preview position")
		}
		if err := preview(i); err != nil {
			return err
		}
		reply = rankFrame{}
		if err := decoder.Decode(&reply); err != nil {
			return err
		}
		if reply.PreviewIndex != nil {
			return fmt.Errorf("unexpected repeated local preview")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if reply.Error != "" || len(reply.Scores) != len(docs) {
		return nil, fmt.Errorf("local passage ranking unavailable")
	}
	ordered := func(scores []float64) []int {
		indices := make([]int, len(scores))
		for i := range indices {
			indices[i] = i
		}
		sort.SliceStable(indices, func(i, j int) bool { return scores[indices[i]] > scores[indices[j]] })
		return indices
	}
	full := ordered(reply.Scores)
	strong := -1
	for i, c := range pool {
		if c.bilingualConcepts >= 2 && (strong < 0 || c.bilingualRank < pool[strong].bilingualRank) {
			strong = i
		}
	}
	if !request.CompareEpisodes || len(reply.Facets) == 0 {
		// Keep two candidates supported by the independent first-stage ranks.
		// The passage classifier can mistake a paraphrase or a quoted term
		// for a merely related statement.
		ordered := make([]int, 0, len(full))
		used := map[int]bool{}
		add := func(i int) {
			if !used[i] {
				used[i] = true
				ordered = append(ordered, i)
			}
		}
		for _, i := range full[:min(3, len(full))] {
			add(i)
		}
		if strong >= 0 {
			add(strong)
		}
		for i := 0; i < min(2, len(full)); i++ {
			add(i)
		}
		for _, i := range full {
			add(i)
		}
		return refinePassageOrder(ordered, reply.RefinedOrder)
	}
	// Separate question facets can each supply evidence. Fill the remaining
	// slots with the best matches for the complete question.
	out := []int{full[0]}
	seen := map[int]bool{full[0]: true}
	if strong >= 0 && !seen[strong] {
		out = append(out, strong)
		seen[strong] = true
	}
	add := func(i int) {
		if !seen[i] {
			out = append(out, i)
			seen[i] = true
		}
	}
	paired := pairedFacetPassages(reply.Facets, pool, request.AnchorEpisodeID)
	for rank := 0; rank < 2; rank++ {
		for _, side := range paired {
			if rank < len(side) {
				add(side[rank])
			}
		}
	}
	for _, facet := range reply.Facets {
		if len(facet) != len(docs) {
			return nil, fmt.Errorf("incomplete local passage scores")
		}
		for _, i := range ordered(facet)[:min(2, len(facet))] {
			if facet[i] != unscoredFacet {
				add(i)
			}
		}
	}
	for _, side := range paired {
		if len(side) > 2 {
			add(side[2])
		}
	}
	for _, i := range full {
		if !seen[i] {
			out = append(out, i)
		}
	}
	return out, nil
}

// Preserve native nominations for exact terms while allowing the instruction-
// aware ranker to contribute paraphrases from the same authorized pool.
func refinePassageOrder(native, refined []int) ([]int, error) {
	if len(refined) == 0 {
		return native, nil
	}
	if len(refined) > 26 {
		return nil, fmt.Errorf("invalid local shortlist size")
	}
	used := make(map[int]bool, len(native))
	for _, i := range refined {
		if i < 0 || i >= len(native) || used[i] {
			return nil, fmt.Errorf("invalid local shortlist position")
		}
		used[i] = true
	}
	clear(used)
	out := make([]int, 0, len(native))
	add := func(indices []int) {
		for _, i := range indices {
			if !used[i] {
				used[i] = true
				out = append(out, i)
			}
		}
	}
	add(refined[:1])
	add(native[:min(1, len(native))])
	add(refined[1:min(3, len(refined))])
	add(native[:min(2, len(native))])
	add(refined)
	add(native)
	return out, nil
}
