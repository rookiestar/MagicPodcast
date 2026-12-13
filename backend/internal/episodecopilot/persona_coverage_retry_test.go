package episodecopilot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDelayedCoverageRetryCanReplaceSlowCoverageOnlyWithDirectAnswer(t *testing.T) {
	for _, tc := range []struct {
		name      string
		retry     coverageDecision
		wantRetry bool
	}{
		{"quoted answer", coverageDecision{sufficient: true, answer: "曾把五分之一用于前瞻研究。 [库内 S1]"}, true},
		{"sufficient without a checked answer", coverageDecision{sufficient: true}, false},
		{"insufficient", coverageDecision{}, false},
		{"service error", coverageDecision{err: errors.New("temporary failure")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Service{workRoot: t.TempDir(), comparisonDraft: make(chan struct{}, 1)}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			primary := t.TempDir()
			primaryCanEnd := make(chan struct{})
			primaryEnded := make(chan struct{})
			got := s.coverageWithRetry(ctx, primary, time.Millisecond, func(callCtx context.Context, dir string) coverageDecision {
				if dir == primary {
					defer close(primaryEnded)
					select {
					case <-primaryCanEnd:
						return coverageDecision{sufficient: true, answer: "正常回答"}
					case <-callCtx.Done():
						return coverageDecision{err: callCtx.Err()}
					}
				}
				if !tc.wantRetry {
					close(primaryCanEnd)
				}
				return tc.retry
			})
			if tc.wantRetry {
				require.Equal(t, tc.retry, got)
			} else {
				require.Equal(t, "正常回答", got.answer)
			}
			select {
			case <-primaryEnded:
			case <-ctx.Done():
				t.Fatal("losing primary execution was not cancelled")
			}
			require.Eventually(t, func() bool { return len(s.comparisonDraft) == 0 }, time.Second, time.Millisecond)
		})
	}
}

func TestDelayedCoverageRetrySkipsPromptAnswer(t *testing.T) {
	s := &Service{workRoot: t.TempDir(), comparisonDraft: make(chan struct{}, 1)}
	primary := t.TempDir()
	got := s.coverageWithRetry(context.Background(), primary, time.Hour, func(_ context.Context, dir string) coverageDecision {
		return coverageDecision{answer: dir}
	})
	require.Equal(t, primary, got.answer)
}

func TestDelayedCoverageRetryDoesNotWaitForBusySlot(t *testing.T) {
	s := &Service{workRoot: t.TempDir(), comparisonDraft: make(chan struct{}, 1)}
	s.comparisonDraft <- struct{}{}
	primary := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	defer cancel()
	finished := make(chan string, 2)
	got := s.coverageWithRetry(ctx, primary, time.Millisecond, func(callCtx context.Context, dir string) coverageDecision {
		finished <- dir
		<-callCtx.Done()
		return coverageDecision{err: callCtx.Err()}
	})
	require.ErrorIs(t, got.err, context.DeadlineExceeded)
	require.Equal(t, primary, <-finished)
	require.Empty(t, finished)
	require.Len(t, s.comparisonDraft, 1)
}
