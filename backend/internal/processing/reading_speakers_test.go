package processing

import (
	"context"
	"slices"
	"strings"
	"testing"

	"magicpodcast/internal/models"
)

func TestSpeakerAliasesRequireUniqueOverlap(t *testing.T) {
	const a, b, c, d, e = "第 1 段 · Speaker 1", "第 1 段 · Speaker 2", "第 2 段 · Speaker 1", "第 2 段 · Speaker 2", "第 3 段 · Speaker 1"
	const strong = "这是可靠重叠证据的一条完整发言"
	input := []TranscriptSegment{
		{Order: 1, Speaker: a, OverlapSpeaker: d, Text: "请再解释一下"},
		{Order: 2, Speaker: b, OverlapSpeaker: c, Text: strong},
		{Order: 3, Speaker: c, Text: "嗯"},
		{Order: 4, Speaker: d, OverlapSpeaker: e, Text: strong},
		{Order: 5, Speaker: e, Text: "继续"},
		{Order: 6, Speaker: "第 3 段 · Speaker 3", Text: "新嘉宾"},
	}
	base := SpeakerAliases(input, nil)
	if base[a] != "Speaker 1" || base[b] != "Speaker 2" || base[c] != base[b] || base[d] != base[a] || base[e] != base[a] || base[input[5].Speaker] != "Speaker 3" {
		t.Fatal(base)
	}
	for _, tc := range []struct {
		name   string
		change func([]TranscriptSegment)
		ids    map[int]uint
	}{
		{"conflicting identities", func([]TranscriptSegment) {}, map[int]uint{1: 1, 5: 2}},
		{"no evidence", func(s []TranscriptSegment) { s[0].OverlapSpeaker = "" }, nil},
		{"short response", func(s []TranscriptSegment) { s[0].Text = "好的" }, nil},
		{"ambiguous words", func(s []TranscriptSegment) { s[0].NeedsReview = true }, nil},
		{"many to one", func(s []TranscriptSegment) { s[1].OverlapSpeaker = d }, nil},
		{"one to many", func(s []TranscriptSegment) { s[1].Speaker = a }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			segments := slices.Clone(input)
			tc.change(segments)
			aliases := SpeakerAliases(segments, tc.ids)
			if aliases[a] == aliases[d] || aliases[a] == aliases[c] || aliases[e] == aliases[a] {
				t.Fatal(aliases)
			}
			if tc.ids != nil && (aliases[d] == aliases[e] || aliases[b] != base[b] || aliases[input[5].Speaker] != base[input[5].Speaker]) {
				t.Fatal(aliases)
			}
		})
	}
}

func TestReadingTranscriptKeepsSourceAndScopesConfirmation(t *testing.T) {
	ctx := context.Background()
	plain := ArtifactContent{Content: "原文", Segments: []TranscriptSegment{{Order: 1, Speaker: "Speaker 1"}}}
	if got, err := ReadingTranscript(ctx, nil, models.EpisodeArtifactSet{}, plain); err != nil || got.Content != plain.Content || got.Segments[0].ReadingSpeaker != "" {
		t.Fatal(got, err)
	}
	db := openProcessingTestDB(t)
	ep := createProcessingEpisode(t, db, true, "reader")
	artifact := models.EpisodeArtifactSet{ID: 54, EpisodeID: ep.ID}
	const a, b = "第 1 段 · Speaker 1", "第 2 段 · Speaker 2"
	raw := ArtifactContent{Content: "原始稿", TimelineSHA256: "unchanged", Segments: []TranscriptSegment{
		{Order: 1, Speaker: a, OverlapSpeaker: b, Text: "这里说的是书中第 1 段的原始文字"},
		{Order: 2, Speaker: b, StartMS: 12160000, Text: "原话不变"},
	}}
	original := slices.Clone(raw.Segments)
	fallback := independentSpeakers(raw)
	if fallback.Segments[0].ReadingSpeaker == fallback.Segments[1].ReadingSpeaker || !strings.Contains(fallback.Content, original[1].Text) || strings.Contains(fallback.Content, "段 ·") {
		t.Fatal(fallback)
	}
	person := models.Person{StableKey: "host", DisplayName: "主持人甲"}
	if err := db.Create(&person).Error; err != nil {
		t.Fatal(err)
	}
	attr := models.SpeechAttribution{EpisodeID: ep.ID, SourceKind: models.SpeechSourceTranscript, SourceVersion: "artifact-54", PersonID: &person.ID, FragmentOrder: 1, SpeakerLabel: a, Text: raw.Segments[0].Text, Status: models.SpeechAttributionStatusConfirmed}
	c := models.PersonUserConfirmation{EpisodeID: ep.ID, Kind: models.PersonConfirmationKindAttribution, AssignedPersonID: &person.ID, SourceKind: attr.SourceKind, SourceVersion: attr.SourceVersion, FragmentOrder: 1, SpeakerLabel: a, SourceText: attr.Text, Status: attr.Status}
	for _, row := range []any{&attr, &c} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	read := func() ArtifactContent {
		t.Helper()
		view, err := ReadingTranscript(ctx, db, artifact, raw)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(original, raw.Segments) || view.TimelineSHA256 != raw.TimelineSHA256 || strings.Contains(view.Content, "段 ·") || !strings.Contains(view.Content, attr.Text) || !strings.Contains(view.Content, "Speaker 1 03:22:40") {
			t.Fatal(view)
		}
		return view
	}
	view := read()
	if strings.Count(view.Content, person.DisplayName) != 1 || view.Segments[0].ReadingSpeaker != view.Segments[1].ReadingSpeaker {
		t.Fatal(view)
	}
	if err := db.Model(&c).Update("source_text", "旧版本").Error; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read().Content, person.DisplayName) {
		t.Fatal("stale confirmation used")
	}
	artifact.ID++
	if strings.Contains(read().Content, person.DisplayName) {
		t.Fatal("confirmation leaked across versions")
	}
}
