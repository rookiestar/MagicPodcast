package experts

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
	"magicpodcast/internal/stance"
)

// ChatSource is deliberately independent of conversations. The episode
// assistant can use the same retrieval path without an owner or private state.
type ChatSource struct {
	QuoteDigest   string `json:"quote_digest,omitempty"`
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	Quote         string `json:"quote"`
	URL           string `json:"url"`
	PublishedAt   string `json:"published_at"`
	Topic         string `json:"topic"`
	EpisodeID     uint   `json:"episode_id,omitempty"`
	PersonID      uint   `json:"person_id,omitempty"`
	SourceVersion string `json:"source_version,omitempty"`
	FragmentOrder int    `json:"fragment_order"`
	StartMS       int64  `json:"start_ms,omitempty"`
	PublicID      uint   `json:"public_id,omitempty"`
	PublicKind    string `json:"public_kind,omitempty"`
	StatementKind string `json:"statement_kind,omitempty"`
}

type chatEvidence struct {
	sources      []ChatSource
	valid        map[ChatSource]bool
	supplemental map[ChatSource]bool
	incomplete   bool
}

// Topic enrichment can arrive later; it is neither proof nor source identity.
func (src ChatSource) key() ChatSource {
	if src.Quote != "" {
		src.QuoteDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(src.Quote)))
		src.Quote = ""
	}
	src.Topic = ""
	return src
}
func (e *chatEvidence) current(sources []ChatSource) bool {
	for _, src := range sources {
		if !e.valid[src.key()] {
			return false
		}
	}
	return true
}
func (e *chatEvidence) add(src ChatSource) {
	key := src.key()
	if e.valid[key] || strings.TrimSpace(src.Quote) == "" {
		return
	}
	e.valid[key] = true
	e.sources = append(e.sources, src)
}

type chatPair struct{ episode, person uint }

// Re-read current attribution, transcript version and original text even when
// there are no extracted statements yet. Never query a Cartesian set of IDs.
func (s *Service) chatEvidence(ctx Ctx, id, onlyEpisode uint) (chatEvidence, error) {
	e := chatEvidence{valid: make(map[ChatSource]bool), supplemental: make(map[ChatSource]bool)}
	if err := s.ensureExpert(id); err != nil {
		return e, err
	}
	links, err := s.activeAppearances(id)
	if err != nil {
		return e, err
	}
	episodes := make([]uint, 0, len(links))
	for _, a := range links {
		if onlyEpisode == 0 || a.EpisodeID == onlyEpisode {
			episodes = append(episodes, a.EpisodeID)
		}
	}
	infos, err := s.loadEpisodeInfos(episodes)
	if err != nil {
		return e, err
	}
	hints := map[chatPair][]models.ExpertStatement{}
	var rows []models.ExpertStatement
	// An empty timeline still permits raw speech. A failed read can hide an
	// explicit withdrawal, so it cannot be interpreted as an empty timeline.
	query := s.db.WithContext(ctx).Where("expert_id = ?", id)
	if onlyEpisode != 0 {
		query = query.Where("episode_id = ?", onlyEpisode)
	}
	if err := query.Order("id").Find(&rows).Error; err != nil {
		return e, err
	}
	for _, row := range rows {
		k := chatPair{row.EpisodeID, row.PersonID}
		hints[k] = append(hints[k], row)
	}
	for _, a := range links {
		if ctx.Err() != nil {
			return e, ctx.Err()
		}
		info, ok := infos[a.EpisodeID]
		if !ok || info.Deleted || (a.Basis != models.ExpertBasisUserConfirmed && a.Basis != models.ExpertBasisSystemVerified) {
			continue
		}
		pv := s.loadPeopleView(ctx, a.EpisodeID)
		if !pv.available || pv.version == "" || pv.version != a.SourceVersion || pv.people[a.PersonID].Status == personidentity.StatusPending {
			e.incomplete = true
			continue
		}
		if pv.excluded[a.PersonID] || pv.people[a.PersonID].Status != personidentity.StatusConfirmed {
			continue
		}
		facts, err := s.people.ReliableSpeech(ctx, a.EpisodeID, a.PersonID)
		if err != nil {
			e.incomplete = true
			continue
		}
		byOrder := make(map[int]personidentity.AttributionFact, len(facts))
		for _, f := range facts {
			if f.SourceVersion == pv.version && f.Current && f.Status == personidentity.StatusConfirmed && f.SourceKind == personidentity.SourceTranscript &&
				f.PersonID != nil && *f.PersonID == a.PersonID && f.EpisodeID == a.EpisodeID {
				byOrder[f.FragmentOrder] = f
			}
		}
		matched := map[int][]models.ExpertStatement{}
		removed := map[int][]models.ExpertStatement{}
		for _, row := range hints[chatPair{a.EpisodeID, a.PersonID}] {
			var orders []int
			anchored := row.SourceVersion == pv.version && json.Unmarshal([]byte(row.FragmentOrders), &orders) == nil && len(orders) > 0
			if row.Status == models.ExpertStatementWithdrawn {
				// A corrected transcript may change punctuation or renumber
				// fragments. Do not fall back to the original passage as a whole.
				needle := originalText(row.Quote)
				for n, part := range byOrder {
					if anchored && !slices.Contains(orders, n) {
						continue
					}
					if sameWithdrawnExcerpt(needle, originalText(part.Text)) {
						removed[n] = append(removed[n], row)
					}
				}
				continue
			}
			if anchored {
				if order, _, found := locateQuote(row.Quote, byOrder, orders); found {
					matched[order] = append(matched[order], row)
				}
			}
		}
		for _, f := range facts {
			if current, ok := byOrder[f.FragmentOrder]; !ok || current != f {
				continue
			}
			src := ChatSource{Kind: "podcast", EpisodeID: a.EpisodeID, PersonID: a.PersonID, SourceVersion: pv.version, FragmentOrder: f.FragmentOrder, StartMS: f.StartMS, Title: info.PodcastTitle + " · " + info.Title,
				URL: fmt.Sprintf("/episodes/%d?tab=transcript&artifact=transcript&source=%s&fragment=%d", a.EpisodeID, url.QueryEscape(pv.version), f.FragmentOrder)}
			if !info.PublishedAt.IsZero() {
				src.PublishedAt = info.PublishedAt.Format(time.RFC3339)
			}
			active := matched[f.FragmentOrder]
			if revoked := removed[f.FragmentOrder]; len(revoked) > 0 {
				// A fragment may be only partly extracted. Keep the original
				// sentences outside both the withdrawal and the existing hints.
				for _, sentence := range independentSentences(src, f.Text, revoked, active) {
					src.Quote = sentence
					if len(active) > 0 {
						e.supplemental[src.key()] = true
					}
					e.add(src)
				}
				for _, hint := range active {
					if hint.Status != models.ExpertStatementActive {
						continue
					}
					row, visible := statementAfterWithdrawals(revoked, hint)
					if !visible || !stance.AttributedClaim(f.Text, row.Quote, row.Statement) {
						continue
					}
					src.Quote, src.Topic, src.StatementKind = row.Quote, row.Topic, row.Kind
					e.add(src)
				}
				continue
			}
			if len(active) > 0 {
				last := active[len(active)-1]
				src.Topic, src.StatementKind = last.Topic, last.Kind
			}
			src.Quote = strings.TrimSpace(f.Text)
			e.add(src)
		}
	}
	if onlyEpisode == 0 {
		items, err := s.PublicEvidence(ctx, id)
		if err != nil {
			e.incomplete = true
		}
		for _, p := range items {
			if err != nil || p.ExpertID != id || p.ID == 0 || (p.Kind != "authored" && p.Kind != "interview" && p.Kind != "institution") {
				continue
			}
			e.add(ChatSource{Kind: "public", Title: p.Title, Quote: p.Quote, URL: p.URL, PublishedAt: p.PublishedAt, Topic: p.Topic, PublicID: p.ID, PublicKind: p.Kind})
		}
	}
	return e, ctx.Err()
}

// A withdrawal can precede extraction of other claims in the same fragment.
// Only reuse complete sentences outside an unambiguous original quotation.
// Never guess the boundaries after renumbering or an ambiguous transcription.
func independentSentences(src ChatSource, speech string, revoked, hints []models.ExpertStatement) []string {
	if len(revoked) == 0 || strings.ContainsAny(speech, "“”「」『』\"") {
		return nil
	}
	for _, row := range revoked {
		var orders []int
		if row.SourceVersion != src.SourceVersion || json.Unmarshal([]byte(row.FragmentOrders), &orders) != nil ||
			!slices.Contains(orders, src.FragmentOrder) || strings.Count(speech, row.Quote) != 1 {
			return nil
		}
	}
	// A hint can span part of two sentences. Exclude every touched
	// sentence, including when the hint itself fails attribution checks.
	type span struct{ start, end int }
	covered := make([]span, 0, len(hints))
	for _, hint := range hints {
		quote := strings.TrimSpace(hint.Quote)
		at := strings.Index(speech, quote)
		if quote == "" || at < 0 || at != strings.LastIndex(speech, quote) {
			return nil
		}
		covered = append(covered, span{at, at + len(quote)})
	}
	var result []string
	start := 0
	for i, r := range speech {
		if !strings.ContainsRune("。！？", r) {
			continue
		}
		end := i + len(string(r))
		from := start
		start = end
		if slices.ContainsFunc(covered, func(c span) bool {
			return c.start < end && from < c.end
		}) {
			continue
		}
		sentence := strings.TrimSpace(speech[from:end])
		if !stance.AttributedClaim(speech, sentence, sentence) {
			continue
		}
		row := models.ExpertStatement{
			ExpertID: revoked[0].ExpertID, EpisodeID: src.EpisodeID, PersonID: src.PersonID,
			Quote: sentence, Statement: sentence,
		}
		if !withdrawnClaim(revoked, row) {
			result = append(result, sentence)
		}
	}
	return result
}

func (s *Service) ChatSourcesCurrent(ctx Ctx, id uint, sources []ChatSource) bool {
	// Revalidation runs repeatedly during generation. A single-episode
	// question must not keep scanning unrelated appearances or public pages.
	var onlyEpisode uint
	for _, src := range sources {
		if src.Kind != "podcast" || src.EpisodeID == 0 || onlyEpisode != 0 && src.EpisodeID != onlyEpisode {
			onlyEpisode = 0
			break
		}
		onlyEpisode = src.EpisodeID
	}
	e, err := s.chatEvidence(ctx, id, onlyEpisode)
	return err == nil && e.current(sources)
}

func (s *Service) ChatSources(ctx Ctx, id uint, question, topic string, onlyEpisodeID uint, before time.Time) ([]ChatSource, error) {
	e, err := s.chatEvidence(ctx, id, onlyEpisodeID)
	if err != nil {
		return nil, err
	}
	return e.selectSources(question, topic, before), nil
}

func chatDate(value string) time.Time {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t
	}
	return parseFlexibleTime(value)
}

// The same verbatim excerpt can occur in trailers, reposts and full episodes.
// Punctuation or spacing alone must not turn one source into independent evidence.
func originalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, text)
}

func chatTerms(text string) map[string]bool {
	terms := map[string]bool{}
	for _, part := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		rs := []rune(part)
		if len(rs) < 2 {
			continue
		}
		terms[part] = true
		for i := 1; i < len(rs); i++ {
			terms[string(rs[i-1:i+1])] = true
		}
	}
	return terms
}

var contrary = regexp.MustCompile("但|不再|相反|例外|反对|改变|除非|以前|过去|后来|现在|未必|否认|条件|并非|不能|只有|不建议")

// Date filtering precedes ranking. Reserve places for recent and contrary
// evidence and each independent appearance before filling with near duplicates.
func (e *chatEvidence) selectSources(question, topic string, before time.Time) []ChatSource {
	after, _ := chatDateBounds(question)
	return e.selectWindow(question, topic, after, before)
}

func (e *chatEvidence) selectWindow(question, topic string, after, before time.Time) []ChatSource {
	type hit struct {
		src   ChatSource
		score int
		date  time.Time
	}
	terms := chatTerms(question + " " + topic)
	var hits []hit
	for _, src := range e.sources {
		date := chatDate(src.PublishedAt)
		if (!after.IsZero() && date.Before(after)) || (!before.IsZero() && (date.IsZero() || date.After(before))) {
			continue
		}
		body := strings.ToLower(src.Quote + " " + src.Topic)
		matchedText := false
		score := 0
		if topic != "" && src.Topic == topic {
			score += 8
		}
		for term := range terms {
			if strings.Contains(body, term) {
				matchedText = true
				score += 3
			} else if strings.Contains(strings.ToLower(src.Title), term) {
				score++
			}
		}
		// Extra raw sentences in partially extracted fragments need a
		// match in the sentence itself. A title match alone is insufficient.
		if !matchedText && len(e.supplemental) > 0 && e.supplemental[src.key()] {
			continue
		}
		hits = append(hits, hit{src, score, date})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].date.After(hits[j].date)
	})
	var out []ChatSource
	seen := map[string]bool{}
	used := map[string]bool{}
	n := 0
	add := func(src ChatSource) {
		key := originalText(src.Quote)
		if key == "" || seen[key] || len(out) >= 18 || n+len(src.Quote) > 32000 {
			return
		}
		n += len(src.Quote)
		seen[key] = true
		used[fmt.Sprintf("%d/%d", src.EpisodeID, src.PublicID)] = true
		out = append(out, src)
	}
	var recent, early, opposing, external *hit
	for i := range hits {
		h := &hits[i]
		if i < 3 {
			add(h.src)
		}
		if h.score == 0 && hits[0].score > 0 {
			continue
		}
		if recent == nil || h.date.After(recent.date) {
			recent = h
		}
		if !h.date.IsZero() && (early == nil || h.date.Before(early.date)) {
			early = h
		}
		if opposing == nil && contrary.MatchString(h.src.Quote) {
			opposing = h
		}
		if external == nil && h.src.Kind == "public" {
			external = h
		}
	}
	for _, h := range []*hit{recent, early, opposing, external} {
		if h != nil {
			add(h.src)
		}
	}
	for _, h := range hits {
		if !used[fmt.Sprintf("%d/%d", h.src.EpisodeID, h.src.PublicID)] {
			add(h.src)
		}
	}
	for _, h := range hits {
		add(h.src)
	}
	if out == nil {
		return []ChatSource{}
	}
	return out
}
