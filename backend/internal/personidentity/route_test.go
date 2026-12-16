package personidentity

import (
	"context"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/codexruntime"
	"testing"
	"time"
)

func TestIdentityRoute(t *testing.T) {
	runtime := &speakerGroupRuntime{}
	s := NewRuntimeSuggester(nil, t.TempDir())
	src := EpisodeSources{ShowNotes: "本集主播林言。", Segments: []Segment{{Order: 1, SpeakerLabel: "A", Text: "我是林言。"}}}
	calls := 0
	task := airouting.Task{ID: "job", Authorized: func() bool { return true }, Dispatch: func(ctx context.Context, step airouting.Step) (out airouting.Outcome, err error) {
		calls++
		require.Equal(t, "job/identity", step.ID)
		require.Equal(t, codexruntime.Selection{ID: codexruntime.IdentityProfile}, *step.Input.Selection)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), 150*time.Second)
		req := step.Input.ExecutionRequest
		snap, e := runtime.CreateExecution(ctx, req)
		require.NoError(t, e)
		final, e := runtime.GetExecution(ctx, snap.ID)
		out.Data = final.Result
		return out, e
	}}
	_, err := s.Suggest(airouting.WithTask(context.Background(), task), src)
	require.NoError(t, err)
	s.stallTimeout = time.Millisecond * 10
	task.Dispatch = func(ctx context.Context, step airouting.Step) (airouting.Outcome, error) {
		calls++
		<-ctx.Done()
		return airouting.Outcome{}, ctx.Err()
	}
	_, err = s.Suggest(airouting.WithTask(context.Background(), task), src)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 2, calls)
}
