package processing

import (
	"context"
	"fmt"

	"gorm.io/gorm"
	"magicpodcast/internal/models"
)

// SpeakerSplitSource is scoped to an original label, anchored by its first
// utterance. It is never an attribution of transcript words to a person.
const SpeakerSplitSource = "speaker_split"

func IsPartSpeaker(label string) bool { return speakerPart(label) != 0 }

// ReadingAliases applies explicit separations after the evidence-based pass.
// Removing a separation restores inference, including its conflict checks.
func ReadingAliases(ctx context.Context, db *gorm.DB, episodeID uint, version string, segments []TranscriptSegment, ids map[int]uint) (map[string]string, map[string]bool, error) {
	aliases := SpeakerAliases(segments, ids)
	if len(aliases) == 0 {
		return nil, nil, nil
	}
	var rows []models.PersonUserConfirmation
	if err := db.WithContext(ctx).Where("episode_id = ? AND source_version = ? AND source_kind = ? AND kind = ? AND status = ?", episodeID, version, SpeakerSplitSource, models.PersonConfirmationKindAttribution, models.SpeechAttributionStatusConfirmed).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	anchors := make(map[int]models.PersonUserConfirmation, len(rows))
	for _, row := range rows {
		anchors[row.FragmentOrder] = row
	}
	split := map[string]bool{}
	counts := map[string]int{}
	seen := map[string]bool{}
	for _, alias := range aliases {
		counts[alias]++
	}
	next := len(counts)
	for _, seg := range segments {
		if seen[seg.Speaker] {
			continue
		}
		seen[seg.Speaker] = true
		row, ok := anchors[seg.Order]
		if !ok || row.SpeakerLabel != seg.Speaker || row.SourceText != seg.Text {
			continue
		}
		split[seg.Speaker] = true
		alias := aliases[seg.Speaker]
		if counts[alias] > 1 {
			next++
			counts[alias]--
			aliases[seg.Speaker] = fmt.Sprintf("Speaker %d", next)
		}
	}
	return aliases, split, nil
}
