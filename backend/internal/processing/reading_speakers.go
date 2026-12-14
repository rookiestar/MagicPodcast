package processing

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"magicpodcast/internal/models"
)

// Only the producer's structured label is parsed. Words in a transcript,
// including spontaneous references to parts, are never rewritten.
var partSpeakerPattern = regexp.MustCompile(`^第 ([1-9][0-9]*) 段 · .+$`)

func speakerPart(label string) int {
	match := partSpeakerPattern.FindStringSubmatch(label)
	if match == nil {
		return 0
	}
	n, err := strconv.Atoi(match[1])
	if err != nil {
		return 0
	}
	return n
}

// SpeakerAliases assigns anonymous names within one immutable timeline. The
// overlap evidence comes from joinBoundary, which already checks words and time.
// At each seam only mutual one-to-one links can carry a group forward.
func SpeakerAliases(segments []TranscriptSegment, confirmed map[int]uint) map[string]string {
	part := map[string]int{}
	var labels []string
	for _, s := range segments {
		if _, ok := part[s.Speaker]; ok {
			continue
		}
		n := speakerPart(s.Speaker)
		if n == 0 {
			return nil
		}
		part[s.Speaker] = n
		labels = append(labels, s.Speaker)
	}
	if len(labels) == 0 {
		return nil
	}
	type edge struct{ from, to string }
	prev, next := map[string]string{}, map[string]string{}
	link := func(m map[string]string, a, b string) {
		if old, seen := m[a]; seen && old != b {
			m[a] = ""
		} else {
			m[a] = b
		}
	}
	anchors := map[edge]bool{}
	strong := map[edge]bool{}
	for _, s := range segments {
		a, b := s.Speaker, s.OverlapSpeaker
		if b == "" || part[b]-part[a] != 1 || s.NeedsReview {
			continue
		}
		link(prev, b, a)
		link(next, a, b)
		words, _ := boundaryWords(s.Text)
		// A backchannel alone is not enough to identify the speaker. Short
		// questions require corroboration by another pair at this same seam.
		if len(words) >= 6 {
			anchors[edge{a, b}] = true
		}
		if len(words) >= 12 {
			strong[edge{a, b}] = true
		}
	}
	pairs := map[int]int{}
	for e := range anchors {
		if prev[e.to] == e.from && next[e.from] == e.to {
			pairs[part[e.to]]++
		}
	}
	roots := map[string]string{}
	ordered := slices.Clone(labels)
	slices.SortStableFunc(ordered, func(a, b string) int { return part[a] - part[b] })
	for _, b := range ordered {
		roots[b] = b
		a := prev[b]
		e := edge{a, b}
		if a != "" && next[a] == b && anchors[e] && (strong[e] || pairs[part[b]] > 1) {
			roots[b] = roots[a]
		}
	}
	// Number base groups first, so a later correction never renumbers other
	// speakers. A conflict in any link invalidates the inferred chain.
	names := map[string]string{}
	for _, label := range labels {
		root := roots[label]
		if _, seen := names[root]; !seen {
			names[root] = fmt.Sprintf("Speaker %d", len(names)+1)
		}
	}
	ids := map[string]uint{}
	conflict := map[string]bool{}
	for _, s := range segments {
		id := confirmed[s.Order]
		if id == 0 {
			continue
		}
		root := roots[s.Speaker]
		if ids[root] != 0 && ids[root] != id {
			conflict[root] = true
		}
		ids[root] = id
	}
	aliases := map[string]string{}
	for _, label := range labels {
		root := roots[label]
		if conflict[root] && label != root {
			names[label] = fmt.Sprintf("Speaker %d", len(names)+1)
			root = label
		}
		aliases[label] = names[root]
	}
	return aliases
}

// Match the same version, original speaker, exact utterance and explicit
// confirmation as the people panel. Anonymous continuity never grants identity.
func ConfirmedSpeakers(ctx context.Context, db *gorm.DB, episodeID uint, version string, segments []TranscriptSegment) (map[int]uint, map[int]string, error) {
	var rows []struct {
		FragmentOrder                         int
		PersonID                              uint
		DisplayName, SpeakerLabel, SourceText string
	}
	err := db.WithContext(ctx).Table("person_user_confirmations AS c").
		Select("c.fragment_order, c.assigned_person_id AS person_id, p.display_name, c.speaker_label, c.source_text").
		Joins("JOIN people p ON p.id=c.assigned_person_id").
		Joins(`JOIN speech_attributions a ON a.episode_id=c.episode_id AND a.source_version=c.source_version
 AND a.source_kind=c.source_kind AND a.fragment_order=c.fragment_order AND a.person_id=c.assigned_person_id
 AND a.status=c.status AND a.speaker_label=c.speaker_label AND a.text=c.source_text`).
		Where("c.episode_id=? AND c.source_version=? AND c.source_kind=? AND c.kind=? AND c.status=?", episodeID, version, models.SpeechSourceTranscript, models.PersonConfirmationKindAttribution, models.SpeechAttributionStatusConfirmed).
		Where("NOT EXISTS (SELECT 1 FROM person_appearance_overrides o WHERE o.episode_id=c.episode_id AND o.person_id=c.assigned_person_id AND o.excluded=1)").Scan(&rows).Error
	if err != nil {
		return nil, nil, err
	}
	ids, names := map[int]uint{}, map[int]string{}
	for _, r := range rows {
		if r.FragmentOrder < 1 || r.FragmentOrder > len(segments) {
			continue
		}
		s := segments[r.FragmentOrder-1]
		if s.Order == r.FragmentOrder && s.Text == r.SourceText && s.Speaker == r.SpeakerLabel {
			ids[s.Order] = r.PersonID
			names[s.Order] = r.DisplayName
		}
	}
	return ids, names, nil
}

// ReadingTranscript derives a per-read view, leaving the stored transcript,
// timeline and the source keys used by existing notes and drafts untouched.
func ReadingTranscript(ctx context.Context, db *gorm.DB, artifact models.EpisodeArtifactSet, content ArtifactContent) (ArtifactContent, error) {
	if len(content.Segments) == 0 || speakerPart(content.Segments[0].Speaker) == 0 {
		return content, nil
	}
	version := fmt.Sprintf("artifact-%d", artifact.ID)
	var names map[int]string
	var aliases map[string]string
	// Read the name decisions and manual splits from a single snapshot.
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ids, confirmed, err := ConfirmedSpeakers(ctx, tx, artifact.EpisodeID, version, content.Segments)
		if err != nil {
			return err
		}
		names = confirmed
		aliases, _, err = ReadingAliases(ctx, tx, artifact.EpisodeID, version, content.Segments, ids)
		return err
	})
	if err != nil {
		return ArtifactContent{}, err
	}
	return withSpeakerLabels(content, aliases, names), nil
}

// Keep the verified timeline readable during a people-store outage. Never infer
// a join when a manual correction may be missing. Exports still fail closed.
func independentSpeakers(content ArtifactContent) ArtifactContent {
	aliases := map[string]string{}
	for _, segment := range content.Segments {
		if _, exists := aliases[segment.Speaker]; !exists {
			aliases[segment.Speaker] = fmt.Sprintf("Speaker %d", len(aliases)+1)
		}
	}
	return withSpeakerLabels(content, aliases, nil)
}

func withSpeakerLabels(content ArtifactContent, aliases map[string]string, names map[int]string) ArtifactContent {
	if len(aliases) == 0 {
		return content
	}
	content.Segments = slices.Clone(content.Segments)
	var text strings.Builder
	text.WriteString("# 逐字稿\n")
	for i, s := range content.Segments {
		alias := aliases[s.Speaker]
		content.Segments[i].ReadingSpeaker = alias
		if name := names[s.Order]; name != "" {
			alias = name
		}
		fmt.Fprintf(&text, "\n%s %s\n%s\n", alias, episodeClock(s.StartMS), s.Text)
	}
	content.Content = text.String()
	return content
}
