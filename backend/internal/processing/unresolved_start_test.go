package processing

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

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
	require.Equal(t, 1, count)

	// Close the writer and reopen the on-disk fixture. The late
	// success can be reconciled only by a read, never by a new upload.
	var file string
	require.NoError(t, db.Raw("SELECT file FROM pragma_database_list WHERE name='main'").Row().Scan(&file))
	require.NotEmpty(t, file)
	pool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	durable, err := gorm.Open(sqlite.Open(file+"?_foreign_keys=on"), &gorm.Config{})
	require.NoError(t, err)
	reopened, err := durable.DB()
	require.NoError(t, err)
	defer reopened.Close()
	probe := &scriptedLarkRunner{steps: []scriptedLarkStep{
		{output: []byte(`{"ok":true,"data":{"has_more":false,"files":[{"type":"file","name":"episode.mp3","token":"one_write"}]}}`)},
	}}
	verifier, _ := newFeishuDriveTestAdapter(t, probe)
	fresh, lookup := newProcessingServiceWithResolver(durable, WithFeishuRetryRecovery(verifier))
	lookup.Set(ProcessingInput{AudioDigest: input.AudioDigest, PipelineVersion: NativeMinutesPipelineVersion})
	again, err := fresh.StartEpisodeProcessing(ctx, scheduled)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.Run.ID)
	require.True(t, again.ReusedTerminal)
	require.Empty(t, probe.calls)
	resumed, err := fresh.RetryProcessingRunWithResolution(ctx, first.ID, &FeishuRetryResolution{})
	require.NoError(t, err)
	var checkpoint models.ProcessingCheckpoint
	require.NoError(t, durable.Where("run_id=?", resumed.Run.ID).First(&checkpoint).Error)
	verified := mustDecodeFeishuCheckpoint(t, []byte(checkpoint.StateJSON))
	require.Equal(t, feishuPhaseDriveUploaded, verified.Phase)
	require.Equal(t, "one_write", verified.FileToken)
	require.Len(t, probe.calls, 1)
	assertNoFeishuWriteCommands(t, probe.calls)
}
