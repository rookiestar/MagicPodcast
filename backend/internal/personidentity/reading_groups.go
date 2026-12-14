package personidentity

import (
	"context"
	"slices"

	"gorm.io/gorm"
	"magicpodcast/internal/models"
	"magicpodcast/internal/processing"
)

// A single-utterance override (including an explicit unassignment) survives
// subsequent bulk matches. It does not confirm a name by itself.
const speakerExceptionSource = "speaker_exception"

func readingTimeline(src EpisodeSources) []processing.TranscriptSegment {
	timeline := make([]processing.TranscriptSegment, len(src.Segments))
	for i, seg := range src.Segments {
		timeline[i] = processing.TranscriptSegment{Order: seg.Order, Speaker: seg.SpeakerLabel, OverlapSpeaker: seg.OverlapSpeaker, StartMS: seg.StartMS, Text: seg.Text, NeedsReview: seg.NeedsReview}
	}
	return timeline
}

func pinSpeaker(tx *gorm.DB, src EpisodeSources, anchor Segment, kind string) error {
	return upsertConfirmation(tx, models.PersonUserConfirmation{EpisodeID: src.EpisodeID, Kind: models.PersonConfirmationKindAttribution, SourceVersion: src.SourceVersion, SourceKind: kind, FragmentOrder: anchor.Order, SourceText: anchor.Text, SpeakerLabel: anchor.SpeakerLabel, Status: StatusConfirmed})
}

func readingOverrides(rows []models.PersonUserConfirmation, version string) (map[string]bool, map[int]bool) {
	split, exceptions := map[string]bool{}, map[int]bool{}
	for _, row := range rows {
		if row.SourceVersion != version || row.Kind != models.PersonConfirmationKindAttribution || row.Status != StatusConfirmed {
			continue
		}
		switch row.SourceKind {
		case processing.SpeakerSplitSource:
			split[row.SpeakerLabel] = true
		case speakerExceptionSource:
			exceptions[row.FragmentOrder] = true
		}
	}
	return split, exceptions
}

func manualOrders(ctx context.Context, tx *gorm.DB, src EpisodeSources, anchor Segment, request ManualMatch) ([]int, error) {
	if request.Scope == "fragment" {
		return []int{anchor.Order}, nil
	}
	if !processing.IsPartSpeaker(anchor.SpeakerLabel) {
		if request.Scope != "speaker" {
			return nil, ErrSourcesChanged
		}
		var orders []int
		for _, seg := range src.Segments {
			if seg.SpeakerLabel == anchor.SpeakerLabel {
				orders = append(orders, seg.Order)
			}
		}
		return orders, nil
	}
	timeline := readingTimeline(src)
	ids, _, err := processing.ConfirmedSpeakers(ctx, tx, src.EpisodeID, src.SourceVersion, timeline)
	if err != nil {
		return nil, err
	}
	aliases, split, err := processing.ReadingAliases(ctx, tx, src.EpisodeID, src.SourceVersion, timeline, ids)
	if err != nil {
		return nil, err
	}
	alias := aliases[anchor.SpeakerLabel]
	if alias == "" {
		return nil, ErrSourcesChanged
	}
	rows, err := loadConfirmations(tx, src.EpisodeID)
	if err != nil {
		return nil, err
	}
	_, exceptions := readingOverrides(rows, src.SourceVersion)
	// An excluded participant is hidden by ConfirmedSpeakers. Do not treat
	// their known utterances as unassigned during a bulk edit.
	for _, row := range rows {
		if row.SourceKind == SourceTranscript && row.Kind == models.PersonConfirmationKindAttribution && row.SourceVersion == src.SourceVersion && row.AssignedPersonID != nil && ids[row.FragmentOrder] == 0 {
			exceptions[row.FragmentOrder] = true
		}
	}
	var orders []int
	hasPeer := false
	for _, seg := range src.Segments {
		if aliases[seg.SpeakerLabel] != alias {
			continue
		}
		if seg.SpeakerLabel != anchor.SpeakerLabel {
			hasPeer = true
		}
		switch request.Scope {
		case "split", "restore":
			if seg.SpeakerLabel != anchor.SpeakerLabel {
				continue
			}
		case "reading", "speaker":
			if request.Scope == "speaker" && seg.SpeakerLabel != anchor.SpeakerLabel {
				continue
			}
			if exceptions[seg.Order] || (ids[seg.Order] != ids[anchor.Order] && (request.Clear || ids[seg.Order] != 0)) {
				continue
			}
		default:
			return nil, ErrInvalidCorrection
		}
		orders = append(orders, seg.Order)
	}
	if len(orders) == 0 || !slices.Equal(orders, request.ExpectedOrders) {
		return nil, ErrSourcesChanged
	}
	if request.Scope == "split" && (!hasPeer || split[anchor.SpeakerLabel] || anchor.Order != orders[0]) || request.Scope == "restore" && (!split[anchor.SpeakerLabel] || anchor.Order != orders[0]) {
		return nil, ErrInvalidCorrection
	}
	return orders, nil
}

// Raw draft evidence remains valid for its original speaker only. Applying an
// older suggestion cannot silently undo explicit decisions made since then.
func validateReadingDraft(tx *gorm.DB, src EpisodeSources, matches []ReviewMatch) error {
	if len(src.Segments) == 0 || !processing.IsPartSpeaker(src.Segments[0].SpeakerLabel) {
		return nil
	}
	rows, err := loadConfirmations(tx, src.EpisodeID)
	if err != nil {
		return err
	}
	_, protected := readingOverrides(rows, src.SourceVersion)
	for _, row := range rows {
		if row.Kind == models.PersonConfirmationKindAttribution && row.SourceVersion == src.SourceVersion && row.SourceKind == SourceTranscript && row.AssignedPersonID != nil {
			protected[row.FragmentOrder] = true
		}
	}
	for _, m := range matches {
		if m.Selected {
			for _, order := range m.Orders {
				if protected[order] {
					return ErrInvalidCorrection
				}
			}
		}
	}
	return nil
}
