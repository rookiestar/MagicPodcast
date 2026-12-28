package processing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
)

func TestFeishuRetryReconcilesUncertainWrites(t *testing.T) {
	const emptyDrive = `{"ok":true,"data":{"has_more":false,"files":[]}}`
	const foundDrive = `{"ok":true,"data":{"has_more":false,"files":[{"type":"file","name":"asset-1.m4a","token":"file_existing"}]}}`
	const foundMinute = `{"ok":true,"data":{"minute":{"title":"asset-1","token":"obcn_existing"}}}`
	for _, tc := range []struct {
		name       string
		phase      string
		code       string
		output     string
		resolution FeishuRetryResolution
		nextPhase  string
	}{
		{name: "reuse uploaded file", phase: feishuPhaseDriveIntent, code: "lark_drive_result_unknown", output: foundDrive, nextPhase: feishuPhaseDriveUploaded},
		{name: "reuse uploaded file despite absence confirmation", phase: feishuPhaseDriveIntent, code: "lark_drive_result_unknown", output: foundDrive, resolution: FeishuRetryResolution{ConfirmedAbsent: true}, nextPhase: feishuPhaseDriveUploaded},
		{name: "require confirmation when no file is found", phase: feishuPhaseDriveIntent, code: "lark_drive_result_unknown", output: emptyDrive},
		{name: "upload again after checking and confirming absence", phase: feishuPhaseDriveIntent, code: "lark_drive_result_unknown", output: emptyDrive, resolution: FeishuRetryResolution{ConfirmedAbsent: true}, nextPhase: feishuPhaseDriveReady},
		{name: "refuse an incomplete Drive listing", phase: feishuPhaseDriveIntent, code: "lark_drive_result_unknown", output: `{"ok":true,"data":{"has_more":true,"files":[]}}`, resolution: FeishuRetryResolution{ConfirmedAbsent: true}},
		{name: "refuse to reupload when the matching file lacks an identity", phase: feishuPhaseDriveIntent, code: "lark_drive_result_unknown", output: strings.Replace(foundDrive, "file_existing", "", 1), resolution: FeishuRetryResolution{ConfirmedAbsent: true}},
		{name: "reuse existing Minute", phase: feishuPhaseMinutesIntent, code: "lark_minutes_result_unknown", output: foundMinute, resolution: FeishuRetryResolution{ExistingURL: "https://test.larkoffice.com/minutes/obcn_existing?from=copy"}, nextPhase: feishuPhaseMinutesCreated},
		{name: "reject Minute with different title", phase: feishuPhaseMinutesIntent, code: "lark_minutes_result_unknown", output: strings.Replace(foundMinute, "asset-1", "asset-2", 1), resolution: FeishuRetryResolution{ExistingURL: "https://test.larkoffice.com/minutes/obcn_existing"}},
		{name: "recreate only the Minute after explicit confirmation", phase: feishuPhaseMinutesIntent, code: "lark_minutes_result_unknown", resolution: FeishuRetryResolution{ConfirmedAbsent: true}, nextPhase: feishuPhaseMinutesReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := openProcessingTestDB(t)
			episode := createProcessingEpisode(t, db, true, "feishu-retry")
			audioPath := filepath.Join(t.TempDir(), "asset-1.m4a")
			require.NoError(t, os.WriteFile(audioPath, []byte("audio"), 0o600))
			audioPath = mustCanonicalPath(t, audioPath)
			digest := strings.Repeat("a", 64)
			runner := &scriptedLarkRunner{}
			if tc.output != "" {
				runner.steps = []scriptedLarkStep{{output: []byte(tc.output)}}
			}
			adapter, err := newFeishuMinutesAdapterWithRunner(
				runner, t.TempDir(),
				func(context.Context, uint) (string, string, error) { return audioPath, digest, nil },
			)
			require.NoError(t, err)
			service, resolver := newProcessingServiceWithResolver(db, WithFeishuRetryRecovery(adapter))
			source := startProcessingRun(t, service, episode.ID)
			state := feishuCheckpoint{Version: feishuCheckpointVersion, Phase: tc.phase, AudioDigest: digest}
			if tc.phase == feishuPhaseMinutesIntent {
				state.FileToken = "file_existing"
			}
			encoded, err := encodeFeishuCheckpoint(state)
			require.NoError(t, err)
			hash := sha256.Sum256(encoded)
			require.NoError(t, db.Create(&models.ProcessingCheckpoint{
				RunID: source.ID, Step: StepTranscription, Adapter: adapter.Name(),
				AdapterVersion: adapter.Version(), Status: ExternalProgressWaiting,
				StateJSON: string(encoded), StateHash: hex.EncodeToString(hash[:]),
			}).Error)
			require.NoError(t, db.Model(&source).Updates(map[string]any{
				"status": models.ProcessingRunStatusFailed, "error_code": tc.code,
			}).Error)

			detail, err := service.GetProcessingRun(ctx, source.ID)
			require.NoError(t, err)
			require.True(t, detail.ExternalResultUnresolved)
			require.Equal(t, tc.phase, detail.FeishuRetryStep)
			_, err = service.RetryProcessingRun(ctx, source.ID)
			require.ErrorIs(t, err, ErrRetryUnsafe)
			retry, err := service.RetryProcessingRunWithResolution(ctx, source.ID, &tc.resolution)
			assertNoFeishuWriteCommands(t, runner.calls)
			if tc.nextPhase == "" {
				require.ErrorAs(t, err, new(*FeishuRetryCheckError))
				var runCount int64
				require.NoError(t, db.Model(&models.EpisodeProcessingRun{}).Where("episode_id = ?", episode.ID).Count(&runCount).Error)
				require.EqualValues(t, 1, runCount)
				after, err := service.GetProcessingRun(ctx, source.ID)
				require.NoError(t, err)
				require.True(t, after.ExternalResultUnresolved)
				return
			}
			require.NoError(t, err)
			require.Equal(t, source.ID, *retry.Run.PreviousRunID)
			after, err := service.GetProcessingRun(ctx, source.ID)
			require.NoError(t, err)
			require.False(t, after.ExternalResultUnresolved)
			require.Empty(t, after.FeishuRetryStep)
			require.Equal(t, tc.code, after.Run.ErrorCode)
			require.Equal(t, models.ProcessingRunStatusFailed, after.Run.Status)
			_, original, err := feishuRetryState(db, after.Run)
			require.NoError(t, err)
			require.Equal(t, tc.phase, original.Phase)
			var copied models.ProcessingCheckpoint
			require.NoError(t, db.Where("run_id = ?", retry.Run.ID).First(&copied).Error)
			require.True(t, checkpointIsValid(copied))
			resolved := mustDecodeFeishuCheckpoint(t, []byte(copied.StateJSON))
			require.Equal(t, tc.nextPhase, resolved.Phase)
			require.False(t, resolved.RemoteResultReconciled)
			if tc.nextPhase != feishuPhaseDriveReady {
				require.Equal(t, "file_existing", resolved.FileToken)
			}
			if tc.nextPhase == feishuPhaseMinutesCreated {
				require.Equal(t, "obcn_existing", resolved.MinuteToken)
				require.Equal(t, "https://test.larkoffice.com/minutes/obcn_existing", resolved.MinuteURL)
			}
			second, err := service.RetryProcessingRunWithResolution(ctx, source.ID, &tc.resolution)
			require.NoError(t, err)
			require.True(t, second.ReusedActive)
			require.Equal(t, retry.Run.ID, second.Run.ID)

			require.NoError(t, db.Model(&retry.Run).Update("status", models.ProcessingRunStatusCompleted).Error)
			resolver.Set(ProcessingInput{AudioDigest: digest, PipelineVersion: "pipeline-v2"})
			scheduled, err := service.StartEpisodeProcessing(ctx, StartRequest{
				EpisodeID: episode.ID, TriggerSource: models.ProcessingTriggerScheduled,
			})
			require.NoError(t, err)
			require.False(t, scheduled.ReusedTerminal)
			require.Equal(t, models.ProcessingRunStatusQueued, scheduled.Run.Status)
			require.Equal(t, "pipeline-v2", scheduled.Run.PipelineVersion)
		})
	}
}

func TestRestartPreservesUploadIntent(t *testing.T) {
	for _, tc := range []struct {
		phase, code string
		legacy      bool
	}{
		{feishuPhaseDriveIntent, "lark_drive_result_unknown", false},
		{feishuPhaseMinutesIntent, "lark_minutes_result_unknown", false},
		{feishuPhaseDriveIntent, "lark_drive_result_unknown", true},
		{feishuPhaseMinutesIntent, "lark_minutes_result_unknown", true},
		{feishuPhaseDriveReady, "interrupted_by_restart", false},
	} {
		name := tc.phase
		if tc.legacy {
			name += "/legacy"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db := openProcessingTestDB(t)
			episode := createProcessingEpisode(t, db, true, "restart")
			runner := &scriptedLarkRunner{}
			adapter, input := newFeishuDriveTestAdapter(t, runner)
			service, resolver := newProcessingServiceWithResolver(db, WithFeishuRetryRecovery(adapter))
			resolver.Set(ProcessingInput{AudioDigest: input.AudioDigest, PipelineVersion: NativeMinutesPipelineVersion})
			source := startProcessingRun(t, service, episode.ID)
			digest := input.AudioDigest
			state := feishuCheckpoint{Version: feishuCheckpointVersion, Phase: tc.phase, AudioDigest: digest}
			if tc.phase == feishuPhaseMinutesIntent {
				state.FileToken = "file_existing"
			}
			encoded, err := encodeFeishuCheckpoint(state)
			require.NoError(t, err)
			hash := sha256.Sum256(encoded)
			require.NoError(t, db.Create(&models.ProcessingCheckpoint{
				RunID: source.ID, Step: StepTranscription, Adapter: adapter.Name(),
				AdapterVersion: adapter.Version(), Status: ExternalProgressWaiting,
				StateJSON: string(encoded), StateHash: hex.EncodeToString(hash[:]),
			}).Error)

			require.NoError(t, db.Model(&source).Updates(map[string]any{
				"status": models.ProcessingRunStatusRunning, "current_step": StepTranscription,
			}).Error)
			if tc.legacy {
				require.NoError(t, db.Model(&source).Updates(map[string]any{
					"status": models.ProcessingRunStatusFailed, "error_code": "interrupted_by_restart", "error_retryable": true,
				}).Error)
			}
			_, err = service.RecoverNonTerminalRuns(ctx, time.Now().UTC())
			require.NoError(t, err)
			detail, err := service.GetProcessingRun(ctx, source.ID)
			require.NoError(t, err)
			require.Equal(t, tc.code, detail.Run.ErrorCode)
			forced := processingStartRequest(episode.ID)
			forced.Force = true
			result, err := service.StartEpisodeProcessing(ctx, forced)
			require.NoError(t, err)
			require.Empty(t, runner.calls)
			if tc.phase == feishuPhaseDriveReady {
				require.False(t, detail.ExternalResultUnresolved)
				require.NotEqual(t, source.ID, result.Run.ID)
				return
			}
			require.True(t, detail.ExternalResultUnresolved)
			require.Equal(t, tc.phase, detail.FeishuRetryStep)
			require.False(t, detail.Run.ErrorRetryable)
			require.True(t, result.ReusedTerminal)
			require.Equal(t, source.ID, result.Run.ID)
			_, err = service.RetryProcessingRun(ctx, source.ID)
			require.ErrorIs(t, err, ErrRetryUnsafe)
			require.Empty(t, runner.calls)
		})
	}
}
