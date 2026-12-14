package processing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// EpisodeSynthesis only exists on an assembled long episode. Keep the model's
// output separate from provider content, including all its local media IDs.
type EpisodeSynthesis struct {
	EpisodeSummary string         `json:"episode_summary,omitempty"`
	Topics         []EpisodeTopic `json:"topics,omitempty"`
	MinuteSources  []MinuteSource `json:"minute_sources,omitempty"`
}

type EpisodeTopic struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	StartMS int64  `json:"start_ms"`
}
type MinuteSource struct {
	StartMS   int64          `json:"start_ms"`
	EndMS     int64          `json:"end_ms"`
	Summary   string         `json:"summary"`
	MediaIDs  []string       `json:"media_ids,omitempty"`
	Decisions []string       `json:"decisions,omitempty"`
	Quotes    []MinutesQuote `json:"quotes,omitempty"`
	Links     []MinutesLink  `json:"links,omitempty"`
}

func (e EpisodeSynthesis) validate(items []MinutesVisualItem) error {
	if e.EpisodeSummary == "" && len(e.Topics) == 0 && len(e.MinuteSources) == 0 {
		return nil
	}
	if !safeEpisodeText(e.EpisodeSummary) || len(e.Topics) == 0 || len(e.MinuteSources) < 2 {
		return errors.New("incomplete episode synthesis")
	}
	for _, t := range e.Topics {
		if !safeEpisodeText(t.Body) || !safeEpisodeText(t.Title) || t.StartMS < 0 || t.StartMS >= e.MinuteSources[len(e.MinuteSources)-1].EndMS {
			return errors.New("invalid episode citation")
		}
	}
	seen := map[string]bool{}
	var end int64
	for _, s := range e.MinuteSources {
		if s.StartMS < 0 || s.StartMS > end || s.EndMS <= end || !safeEpisodeText(s.Summary) {
			return errors.New("invalid episode source")
		}
		end = s.EndMS
		for _, id := range s.MediaIDs {
			if _, ok := lookupMinutesVisualItem(items, id); !ok || seen[id] {
				return errors.New("invalid episode media reference")
			}
			seen[id] = true
		}
	}
	if len(seen) != len(items) {
		return errors.New("unassigned episode media")
	}
	return nil
}
func safeEpisodeText(s string) bool {
	return validPublicMinutesText(s) && !feishuIdentityPattern.MatchString(s) && !minutesSensitiveAnchorPattern.MatchString(s) && !feishuURLHostPattern.MatchString(s)
}
func episodeClock(ms int64) string {
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func (a *FeishuMinutesAdapter) combineParts(ctx context.Context, request TranscriptionRequest, parts []audioPart, results []TranscriptionProgress) (TranscriptionProgress, error) {
	var out TranscriptionProgress
	if len(parts) < 2 || len(parts) != len(results) {
		return out, invalidPart()
	}
	out.RawArtifacts = map[string][]byte{}
	out.SourceRefs = map[string]string{"transcription": "feishu-minutes"}
	out.SkillVersions = cloneStringMap(results[0].SkillVersions)
	for i, p := range parts {
		if err := ctx.Err(); err != nil {
			return TranscriptionProgress{}, err
		}
		r := results[i]
		if p.StartMS < 0 || p.EndMS <= p.StartMS || (i == 0 && p.StartMS != 0) || (i > 0 && (p.StartMS > parts[i-1].EndMS || p.StartMS <= parts[i-1].StartMS || p.EndMS <= parts[i-1].EndMS)) || !validTranscriptSegments(r.Segments) || !safeEpisodeText(r.MinutesSummary) {
			return TranscriptionProgress{}, invalidPart()
		}
		rows := append([]TranscriptSegment(nil), r.Segments...)
		for j := range rows {
			if rows[j].StartMS >= p.EndMS-p.StartMS {
				return TranscriptionProgress{}, invalidPart()
			}
			rows[j].StartMS += p.StartMS
			rows[j].Speaker = fmt.Sprintf("第 %d 段 · %s", i+1, rows[j].Speaker)
		}
		if i > 0 {
			rows = joinBoundary(out.Segments, rows, p.StartMS, parts[i-1].EndMS)
		}
		out.Segments = append(out.Segments, rows...)
		if err := out.appendSource(i, p, r); err != nil {
			return TranscriptionProgress{}, err
		}
	}
	sort.SliceStable(out.Segments, func(i, j int) bool { return out.Segments[i].StartMS < out.Segments[j].StartMS })
	var transcript strings.Builder
	transcript.WriteString("# 逐字稿\n")
	for i, s := range out.Segments {
		out.Segments[i].Order = i + 1
		fmt.Fprintf(&transcript, "\n%s %s\n%s\n", s.Speaker, episodeClock(s.StartMS), s.Text)
	}
	out.Transcript = transcript.String()
	chapters := out.MinutesEnrichment.Chapters
	sort.SliceStable(chapters, func(i, j int) bool { return chapters[i].StartMS < chapters[j].StartMS })
	out.MinutesEnrichment = out.MinutesEnrichment.Public()
	if err := a.synthesize(ctx, request, &out); err != nil {
		return TranscriptionProgress{}, err
	}
	if err := validateMinutesEnrichment(out.MinutesEnrichment); err != nil {
		return TranscriptionProgress{}, invalidPart()
	}
	out.Status = ExternalProgressCompleted
	return out, nil
}

func invalidPart() error {
	return NewAdapterError("episode_assembly_invalid", "分段内容或时间轴不完整，请核对原始转写后重试", false)
}

func (out *TranscriptionProgress) appendSource(i int, p audioPart, r TranscriptionProgress) error {
	prefix := fmt.Sprintf("part-%03d-", i+1)
	for name, b := range r.RawArtifacts {
		out.RawArtifacts[prefix+name] = b
	}
	for key, ref := range r.SourceRefs {
		if key != "transcription" {
			out.SourceRefs[prefix+key] = ref
		}
	}
	e := &out.MinutesEnrichment
	m := r.MinutesEnrichment.Public()
	src := MinuteSource{StartMS: p.StartMS, EndMS: p.EndMS, Summary: r.MinutesSummary, Decisions: m.Decisions, Quotes: m.Quotes, Links: m.Links}
	e.Keywords = append(e.Keywords, m.Keywords...)
	for _, c := range m.Chapters {
		if c.StartMS >= p.EndMS-p.StartMS {
			return invalidPart()
		}
		c.StartMS += p.StartMS
		if c.EndMS > 0 {
			c.EndMS = min(c.EndMS, p.EndMS-p.StartMS) + p.StartMS
		}
		e.Chapters = append(e.Chapters, c)
	}
	previews := r.VisualPreviews
	if len(previews) == 0 && m.Whiteboard != nil && len(r.WhiteboardPreview) > 0 {
		previews = []ManagedMinutesVisual{{Item: minutesVisualItemFromWhiteboard(*m.Whiteboard), Bytes: r.WhiteboardPreview}}
	}
	if len(previews) != len(m.VisualItems) {
		return invalidPart()
	}
	for j, item := range m.VisualItems {
		v := previews[j]
		if v.Item.MediaID != item.MediaID || digestBytes(v.Bytes) != item.SHA256 {
			return invalidPart()
		}
		img, err := sniffManagedImage(v.Bytes)
		if err != nil || img.MediaType != item.MediaType {
			return invalidPart()
		}
		// The legacy whiteboard is singular. Give every visual a unique managed
		// image ID and retain its original alt text and source range.
		item.Type = "image"
		item.MediaID = fmt.Sprintf("image-%d", len(e.VisualItems)+1)
		item.Width, item.Height = img.Width, img.Height
		e.VisualItems = append(e.VisualItems, item)
		out.VisualPreviews = append(out.VisualPreviews, ManagedMinutesVisual{Item: item, Bytes: v.Bytes})
		src.MediaIDs = append(src.MediaIDs, item.MediaID)
	}
	e.MinuteSources = append(e.MinuteSources, src)
	return nil
}

// Compare only utterances that can describe the same audio. An utterance
// starting outside the overlap may still run across the cut. Restrict it
// to a suffix match on the first utterance of the new part.
func joinBoundary(left, right []TranscriptSegment, start, end int64) []TranscriptSegment {
	first := sort.Search(len(left), func(i int) bool { return left[i].StartMS >= start })
	if first > 0 {
		first--
	}
	next := first
	kept := right[:0]
	for j, b := range right {
		if b.StartMS >= end {
			kept = append(kept, right[j:]...)
			break
		}
		match := -1
		var combined string
		for k := next; k < len(left); k++ {
			a := left[k]
			if a.StartMS < start && (j != 0 || b.StartMS > start+1000) {
				continue
			}
			if a.StartMS >= start && (a.StartMS > b.StartMS+1000 || b.StartMS > a.StartMS+1000) {
				continue
			}
			// Short backchannels can genuinely repeat several times per second.
			// Only collapse those on virtually identical timestamps.
			if utf8.RuneCountInString(strings.TrimSpace(b.Text)) < 6 && (a.StartMS > b.StartMS+100 || b.StartMS > a.StartMS+100) {
				continue
			}
			candidate, ok := boundaryText(a.Text, b.Text, a.StartMS < start-1000)
			if !ok {
				continue
			}
			if match != -1 {
				match = -1
				break
			}
			match, combined = k, candidate
		}
		if match >= 0 {
			left[match].Text = combined
			left[match].OverlapSpeaker = b.Speaker
			next = match + 1
			continue
		}
		if next < len(left) {
			b.NeedsReview = true
			left[next].NeedsReview = true
		}
		kept = append(kept, b)
	}
	return kept
}

func boundaryWords(text string) ([]rune, []int) {
	var words []rune
	var idx []int
	for i, r := range text {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		words = append(words, unicode.ToLower(r))
		idx = append(idx, i)
	}
	return words, idx
}

func boundaryText(a, b string, crossing bool) (string, bool) {
	left, _ := boundaryWords(a)
	right, idx := boundaryWords(b)
	if len(left) == 0 || len(right) == 0 {
		return "", false
	}
	if !crossing && slices.Equal(left, right) {
		return a, true
	}
	// Avoid joining repeated fillers and short phrases by coincidence.
	for n := min(len(left), len(right), 1024); n >= 6; n-- {
		if left[len(left)-n] != right[0] || !slices.Equal(left[len(left)-n:], right[:n]) {
			continue
		}
		if n == len(right) {
			return a, true
		}
		if n == len(left) {
			return b, true
		}
		if crossing {
			_, width := utf8.DecodeRuneInString(b[idx[n-1]:])
			return strings.TrimRightFunc(a, unicode.IsPunct) + b[idx[n-1]+width:], true
		}
	}
	return "", false
}
