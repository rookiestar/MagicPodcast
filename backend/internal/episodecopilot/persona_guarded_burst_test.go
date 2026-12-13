package episodecopilot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPersonaBurstsPreserveOrderAndWithdrawals(t *testing.T) {
	for _, stale := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		worker, stop := context.WithCancel(ctx)
		pending := make(chan StreamEvent, 200)
		events := make(chan StreamEvent)
		checks := 0
		evidence := func(valid bool) StreamEvent {
			return StreamEvent{Type: EventTypeEvidence, verifyEvidence: func(context.Context) bool { checks++; return valid }}
		}
		pending <- evidence(true)
		for i := 0; i < 100; i++ {
			pending <- StreamEvent{Type: EventTypeAnswerDelta, Stage: "answer", Message: "原话 "}
		}
		pending <- StreamEvent{Type: EventTypeStatus, Message: "next"}
		pending <- evidence(!stale)
		for i := 0; i < 75; i++ {
			pending <- StreamEvent{Type: EventTypeAnswerDelta, Stage: "answer", Message: "另一段 "}
		}
		pending <- StreamEvent{Type: EventTypeComplete}
		close(pending)
		go guardPersonaEvidence(ctx, stop, pending, events)
		var order []EventType
		var body strings.Builder
		for event := range events {
			order = append(order, event.Type)
			if event.Type == EventTypeAnswerDelta {
				body.WriteString(event.Message)
			}
			if event.Type == EventTypeError {
				require.Equal(t, "person_attribution_changed", event.Code)
			}
		}
		require.Error(t, worker.Err())
		if stale {
			require.Equal(t, []EventType{EventTypeEvidence, EventTypeAnswerDelta, EventTypeStatus, EventTypeError}, order)
			require.Equal(t, strings.Repeat("原话 ", 100), body.String())
		} else {
			require.Equal(t, []EventType{EventTypeEvidence, EventTypeAnswerDelta, EventTypeStatus, EventTypeEvidence, EventTypeAnswerDelta, EventTypeComplete}, order)
			require.Equal(t, strings.Repeat("原话 ", 100)+strings.Repeat("另一段 ", 75), body.String())
		}
		require.LessOrEqual(t, checks, 6)
		cancel()
	}
}

func TestPersonaFirstDeltaDoesNotWaitForNext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, stop := context.WithCancel(ctx)
	pending := make(chan StreamEvent, 32)
	events := make(chan StreamEvent)
	go guardPersonaEvidence(ctx, stop, pending, events)
	pending <- StreamEvent{Type: EventTypeAnswerDelta, Stage: "answer", Message: "第一句话。"}
	select {
	case event := <-events:
		require.Equal(t, "第一句话。", event.Message)
	case <-time.After(time.Second):
		t.Fatal("first available text was delayed")
	}
	close(pending)
	_, open := <-events
	require.False(t, open)
}

func TestPersonaQueuedTextRechecksSameEvidence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, stop := context.WithCancel(ctx)
	pending := make(chan StreamEvent, 32)
	events := make(chan StreamEvent)
	changed := make(chan struct{})
	pending <- StreamEvent{Type: EventTypeEvidence, verifyEvidence: func(context.Context) bool {
		select {
		case <-changed:
			return false
		default:
			return true
		}
	}}
	pending <- StreamEvent{Type: EventTypeAnswerDelta, Stage: "answer", Message: "可见的原话。"}
	go guardPersonaEvidence(ctx, stop, pending, events)
	require.Equal(t, EventTypeEvidence, (<-events).Type)
	require.Equal(t, "可见的原话。", (<-events).Message)
	close(changed)
	pending <- StreamEvent{Type: EventTypeAnswerDelta, Stage: "answer", Message: "过时片段。"}
	pending <- StreamEvent{Type: EventTypeComplete}
	close(pending)
	first := <-events
	require.Equal(t, EventTypeError, first.Type)
	require.Equal(t, "person_attribution_changed", first.Code)
	_, open := <-events
	require.False(t, open)
}
