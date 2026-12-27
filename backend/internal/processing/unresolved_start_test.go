package processing

import (
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
)

func TestManualStartReusesUnresolvedUpload(t *testing.T) {
	ctx := t.Context()
	db := openProcessingTestDB(t)
	episode := createProcessingEpisode(t, db, true, "repeat")
	runner := &scriptedLarkRunner{}
	for i := 0; i < 2; i++ {
		runner.steps = append(runner.steps, scriptedLarkStep{output: []byte(verifiedFeishuDriveUser)}, scriptedLarkStep{output: []byte(`{"unexpected":true}`)})
	}
	adapter, input := newFeishuDriveTestAdapter(t, runner)
	service, resolver := newProcessingServiceWithResolver(db, WithFeishuRetryRecovery(adapter))
	resolver.Set(ProcessingInput{AudioDigest: input.AudioDigest, PipelineVersion: NativeMinutesPipelineVersion})
	store, err := NewDiskArtifactStore(t.TempDir())
	require.NoError(t, err)
	engine, err := NewEngine(service, adapter, &fakeRuntime{}, store, nil)
	require.NoError(t, err)
	first := startProcessingRun(t, service, episode.ID)
	// Pause the simulated write after the request goes out. A second
	// service has only the persisted state, as after a worker restart.
	restarted, secondResolver := newProcessingServiceWithResolver(db, WithFeishuRetryRecovery(adapter))
	secondResolver.Set(ProcessingInput{AudioDigest: input.AudioDigest, PipelineVersion: NativeMinutesPipelineVersion})
	scheduled := processingStartRequest(episode.ID)
	scheduled.TriggerSource = models.ProcessingTriggerScheduled
	runner.steps[1].beforeReturn = func(string) {
		active, err := restarted.StartEpisodeProcessing(ctx, scheduled)
		require.NoError(t, err)
		require.Equal(t, first.ID, active.Run.ID)
		require.True(t, active.ReusedActive)
	}
	failed, err := engine.Advance(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, models.ProcessingRunStatusFailed, failed.Status)
	require.Equal(t, "lark_drive_result_unknown", failed.ErrorCode)
	detail, err := restarted.GetProcessingRun(ctx, first.ID)
	require.NoError(t, err)
	require.True(t, detail.ExternalResultUnresolved)
	recovered, err := restarted.StartEpisodeProcessing(ctx, scheduled)
	require.NoError(t, err)
	require.Equal(t, first.ID, recovered.Run.ID)
	require.True(t, recovered.ReusedTerminal)
	_, err = service.RetryProcessingRun(ctx, first.ID)
	require.ErrorIs(t, err, ErrRetryUnsafe)
	second, err := service.StartEpisodeProcessing(ctx, processingStartRequest(episode.ID))
	require.NoError(t, err)
	require.True(t, second.ReusedTerminal)
	require.Equal(t, first.ID, second.Run.ID)
	forced := processingStartRequest(episode.ID)
	forced.Force = true
	repeated, err := service.StartEpisodeProcessing(ctx, forced)
	require.NoError(t, err)
	require.True(t, repeated.ReusedTerminal)
	require.Equal(t, first.ID, repeated.Run.ID)
	count := 0
	for _, c := range runner.calls {
		if len(c.args) > 1 && c.args[0] == "drive" && c.args[1] == "+upload" {
			count++
		}
	}
	t.Logf("simulated uploads=%d", count)
	require.Equal(t, 1, count)
}
