package episodecopilot

import (
	"context"
	"reflect"
	"strings"
	"time"

	"magicpodcast/internal/personidentity"
)

func (s *Service) personaEvidenceCurrent(ctx context.Context, snapshots map[uint]personidentity.EpisodePeople) bool {
	for episodeID, prior := range snapshots {
		current, err := s.people.ListEpisodePeople(ctx, episodeID)
		if err != nil || current.SourceVersion != prior.SourceVersion || !reflect.DeepEqual(current.People, prior.People) || !reflect.DeepEqual(current.Attributions, prior.Attributions) {
			return false
		}
	}
	return true
}

// Merge only adjacent text that is already waiting. The next control event
// stays in order. Every batch still goes through the live evidence check.
func availablePersonaText(first StreamEvent, queued <-chan StreamEvent) (StreamEvent, *StreamEvent) {
	available := len(queued)
	if first.Type != EventTypeAnswerDelta || available == 0 {
		return first, nil
	}
	var body strings.Builder
	body.WriteString(first.Message)
	for i := 0; i < available && body.Len() < 16<<10; i++ {
		next := <-queued // This guard is the channel's only consumer.
		if next.Type != first.Type || next.Stage != first.Stage {
			first.Message = body.String()
			return first, &next
		}
		body.WriteString(next.Message)
	}
	first.Message = body.String()
	return first, nil
}

// The stream owns both preview visibility and cancellation. A change while the
// model is silent must still retract the evidence and terminate its execution.
func guardPersonaEvidence(ctx context.Context, cancel context.CancelFunc, pending <-chan StreamEvent, events chan<- StreamEvent) {
	defer func() {
		cancel()
		for range pending {
		}
		close(events)
	}()
	ticker := time.NewTicker(750 * time.Millisecond)
	defer ticker.Stop()
	var verify func(context.Context) bool
	var base StreamEvent
	check := func() bool {
		if verify == nil || verify(ctx) {
			return true
		}
		cancel()
		emitFailure(ctx, events, base, "person_attribution_changed", "发言归属或来源已更新，请重新提问。", true)
		return false
	}
	publish := func(event StreamEvent) bool {
		if event.Type == EventTypeEvidence {
			verify = event.verifyEvidence
			base = StreamEvent{ProfileID: event.ProfileID, TranscriptUsed: event.TranscriptUsed, PrivateNoteIncluded: event.PrivateNoteIncluded}
			event.verifyEvidence = nil
		}
		if event.Type == EventTypeEvidence || event.Type == EventTypeComplete || event.Type == EventTypeAnswerDelta {
			if !check() {
				return false
			}
		}
		return emit(ctx, events, event)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !check() {
				return
			}
		case event, ok := <-pending:
			if !ok {
				return
			}
			text, next := availablePersonaText(event, pending)
			if !publish(text) {
				return
			}
			if next != nil && !publish(*next) {
				return
			}
		}
	}
}
