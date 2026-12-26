package personidentity

import (
	"context"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/aibudget"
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
	task.Dispatch = func(ctx context.Context, step airouting.Step) (airouting.Outcome, error) {
		step.Input.AnalysisProgress("reasoning", true)
		step.Input.AnalysisProgress("plan", true)
		step.Input.AnalysisProgress("reasoning", false)
		time.Sleep(3 * s.stallTimeout)
		require.NoError(t, ctx.Err())
		step.Input.AnalysisProgress("plan", false)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("idle timer not resumed")
		}
		return airouting.Outcome{}, ctx.Err()
	}
	_, err = s.Suggest(airouting.WithTask(context.Background(), task), src)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSeparateIdentityPreparationsForSameSource(t *testing.T) {
	t.Setenv("MAGICPODCAST_GRANT_API_KEY", "sk-proj-placeholder-for-local-test-only")
	t.Setenv("MAGICPODCAST_GRANT_ORG", "org-test")
	t.Setenv("MAGICPODCAST_GRANT_PROJECT", "proj_test")
	t.Setenv("MAGICPODCAST_GRANT_ADMIN_TOKEN", "test-token-long-enough-for-fixture")
	runtime := &speakerGroupRuntime{}
	s := NewRuntimeSuggester(runtime, t.TempDir())
	s.Trial = airouting.NewLive(openPersonIdentityDB(t), runtime, s.workRoot, "http://127.0.0.1:1")
	require.NotNil(t, s.Trial)
	l := s.Trial.Ledger()
	ctx := context.Background()
	now := time.Now()
	require.NoError(t, l.Calibrate(ctx, aibudget.Observation{Manual: true, Org: l.Org, Batch: "test", Remaining: 29e6, Observed: now.UnixMilli(), Expires: now.Add(72 * time.Hour).UnixMilli()}, now, 0))
	require.NoError(t, l.Approve(ctx, now.UnixMilli(), 28710000, "identity"))
	require.NoError(t, l.OnlySubscription(ctx, "identity"))
	src := EpisodeSources{EpisodeID: 1, SourceVersion: "same", ShowNotes: "本集主播林言。", Segments: []Segment{{Order: 1, SpeakerLabel: "A", Text: "我是林言。"}}}
	for range 2 {
		_, err := s.Suggest(ctx, src)
		require.NoError(t, err)
	}
	require.Len(t, runtime.requests, 2)
	var rows int64
	require.NoError(t, l.DB.Table("ai_routes").Count(&rows).Error)
	require.EqualValues(t, 2, rows)
}
