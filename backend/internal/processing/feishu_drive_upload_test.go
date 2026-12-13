package processing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const verifiedFeishuDriveUser = `{"identities":{"user":{"status":"ready","available":true,"verified":true,"scope":"drive:file:upload"}}}`

func TestDriveAuthorizationAcceptsAllDriveUploadScopes(t *testing.T) {
	for _, scope := range []string{"drive:file:upload", "drive:file", "drive:drive", ""} {
		t.Run(scope, func(t *testing.T) {
			output := []byte(strings.Replace(verifiedFeishuDriveUser, "drive:file:upload", scope, 1))
			require.NoError(t, driveUploadAuthorizationError(output, nil))
		})
	}
}

func TestFeishuDriveUploadStopsBeforeWriteWhenUserAuthorizationCannotBeVerified(t *testing.T) {
	for _, tc := range []struct {
		name      string
		output    string
		command   error
		code      string
		retryable bool
	}{
		{
			name:   "bot verified but user missing",
			output: `{"identity":"bot","verified":true,"identities":{"bot":{"verified":true},"user":{"status":"missing","available":false,"openId":"private-user-id"}}}`,
			code:   "lark_auth_expired",
		},
		{
			name:   "verified user lacks upload scope",
			output: `{"identities":{"user":{"status":"ready","available":true,"verified":true,"scope":"drive:drive.metadata:readonly"}}}`,
			code:   "lark_permission_denied",
		},
		{
			name:      "verification unsuccessful",
			output:    `{"identities":{"user":{"status":"verify_failed","available":false,"verified":false,"message":"private-user-id"}}}`,
			code:      "lark_drive_auth_check_unavailable",
			retryable: true,
		},
		{
			name:      "verification timed out",
			command:   context.DeadlineExceeded,
			code:      "lark_drive_auth_check_unavailable",
			retryable: true,
		},
		{
			name:      "bot alone cannot satisfy a user check",
			output:    `{"identity":"bot","verified":true,"identities":{"bot":{"available":true,"verified":true}}}`,
			code:      "lark_drive_auth_check_unavailable",
			retryable: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &scriptedLarkRunner{
				steps: []scriptedLarkStep{{output: []byte(tc.output), err: tc.command}},
			}
			adapter, request := newFeishuDriveTestAdapter(t, runner)
			progress, err := adapter.Begin(context.Background(), request)
			var failure *AdapterError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, tc.code, failure.ErrorCode)
			require.Equal(t, tc.retryable, failure.CanRetry)
			require.False(t, failure.ResultUnknown)
			require.Equal(t, feishuPhaseDriveReady, mustDecodeFeishuCheckpoint(t, progress.Checkpoint).Phase)
			require.Len(t, runner.calls, 1)
			require.Equal(t, []string{"auth", "status", "--json", "--verify"}, runner.calls[0].args)
			record, raw := readFeishuDriveTestFailure(t, adapter, request.RunID)
			require.Equal(t, "authorization_check", record["stage"])
			require.Equal(t, "not_started", record["outcome"])
			require.Equal(t, tc.code, record["error_code"])
			require.NotContains(t, raw, "private-user-id")
		})
	}
}

func TestFeishuDriveUploadRecordsUncertainWriteWithoutLeakingCLIOutput(t *testing.T) {
	runner := &scriptedLarkRunner{steps: []scriptedLarkStep{
		{output: []byte(`{"identities":{"user":{"status":"needs_refresh","available":true,"verified":true,"scope":"offline_access drive:file:upload"}}}`)},
		{err: &larkCommandError{
			exitCode: 4,
			stderr: []byte("Uploading: private-episode.mp3\nFile exceeds 20MB, using multipart upload\n" +
				`{"ok":false,"error":{"type":"network","code":1254001,"log_id":"20261213091500123456789ABCDEF012","message":"private-user-id https://example.invalid/signed?secret=private-secret"}}`),
			cause: errors.New("exit status 4"),
		}},
	}}
	adapter, request := newFeishuDriveTestAdapter(t, runner)
	progress, err := adapter.Begin(context.Background(), request)
	var failure *AdapterError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "lark_drive_result_unknown", failure.ErrorCode)
	require.True(t, failure.ResultUnknown)
	require.Equal(t, feishuPhaseDriveIntent, mustDecodeFeishuCheckpoint(t, progress.Checkpoint).Phase)
	_, err = adapter.Resume(context.Background(), request, progress.Checkpoint)
	require.ErrorAs(t, err, &failure)
	require.True(t, failure.ResultUnknown)
	require.Len(t, runner.calls, 2)

	record, raw := readFeishuDriveTestFailure(t, adapter, request.RunID)
	require.Equal(t, "upload", record["stage"])
	require.Equal(t, "unknown", record["outcome"])
	require.Equal(t, "lark_drive_result_unknown", record["error_code"])
	require.Equal(t, float64(4), record["cli_exit_code"])
	require.Equal(t, float64(1254001), record["provider_code"])
	require.Equal(t, "20261213091500123456789ABCDEF012", record["request_id"])
	for _, private := range []string{"private-episode.mp3", "private-user-id", "https://", "private-secret"} {
		require.NotContains(t, raw, private)
	}
}

func newFeishuDriveTestAdapter(t *testing.T, runner *scriptedLarkRunner) (*FeishuMinutesAdapter, TranscriptionRequest) {
	t.Helper()
	audioPath := filepath.Join(mustCanonicalPath(t, t.TempDir()), "episode.mp3")
	require.NoError(t, os.WriteFile(audioPath, []byte("audio"), 0o600))
	digest := strings.Repeat("a", 64)
	adapter, err := newFeishuMinutesAdapterWithRunner(runner, t.TempDir(), func(context.Context, uint) (string, string, error) {
		return audioPath, digest, nil
	})
	require.NoError(t, err)
	request, _ := feishuTestRequest(digest)
	return adapter, request
}

func readFeishuDriveTestFailure(t *testing.T, adapter *FeishuMinutesAdapter, runID uint) (map[string]any, string) {
	t.Helper()
	dir, err := adapter.runDirectory(runID)
	require.NoError(t, err)
	path := filepath.Join(dir, "drive-upload-failures.jsonl")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	decoder := json.NewDecoder(bytes.NewReader(body))
	var record map[string]any
	require.NoError(t, decoder.Decode(&record))
	require.Equal(t, float64(runID), record["run_id"])
	require.False(t, decoder.More())
	return record, string(body)
}
