package codexruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPreparedAssistantWaitsForValidatedPrompt(t *testing.T) {
	host, root := newFakeSDKHostForProfiles(t, map[string]string{"FAKE_CODEX_TRACE_PREPARE": "1"})
	for _, mode := range []string{"activate", "cancel", "invalid", "discard"} {
		t.Run(mode, func(t *testing.T) {
			dir := newExecutionDir(t, root, "preflight-")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			prep := host.PrepareAssistant(ctx, dir, DefaultModelProfileID)
			defer prep.Close()
			require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "account-started")); return err == nil }, 2*time.Second, 10*time.Millisecond)
			file := filepath.Join(dir, "fake-turn-params.json")
			require.NoFileExists(t, file)
			switch mode {
			case "activate":
				snap, err := prep.Start(ctx, "answer", nil)
				require.NoError(t, err)
				events, err := host.SubscribeExecution(ctx, snap.ID)
				require.NoError(t, err)
				require.Contains(t, eventTypes(collectEvents(events)), EventOutputDelta)
				require.Equal(t, "gpt-6.2-sol", observedTurnParameters(t, dir).Model)
				_, err = prep.Start(ctx, "again", nil)
				require.Error(t, err)
				return
			case "cancel":
				cancel()
				_, err := prep.Start(ctx, "cancelled question", nil)
				require.ErrorIs(t, err, context.Canceled)
			case "invalid":
				_, err := prep.Start(ctx, "", nil)
				require.Error(t, err)
			case "discard":
				prep.Close()
			}
			require.NoFileExists(t, file)
		})
	}
}

func TestPreparationDoesNotRetryFailedAccountCheck(t *testing.T) {
	host, root := newFakeSDKHostForProfiles(t, map[string]string{"FAKE_CODEX_UNAUTH": "1"})
	dir := newExecutionDir(t, root, "denied-")
	p := host.PrepareAssistant(context.Background(), dir, DefaultModelProfileID)
	defer p.Close()
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		t.Fatal("no preflight result")
	}
	_, err := p.Start(context.Background(), "answer", nil)
	require.Error(t, err)
	require.Equal(t, ErrorAuthentication, ErrorCode(err))
	require.NoFileExists(t, filepath.Join(dir, "fake-turn-params.json"))
}

func TestPreparedAssistantSlowRetrievalDoesNotSpendStartupTimeout(t *testing.T) {
	host, root := newFakeSDKHostForProfiles(t, map[string]string{"FAKE_CODEX_TRACE_PREPARE": "1"})
	host.config.StartupTimeout = time.Second
	dir := newExecutionDir(t, root, "slow-search-")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p := host.PrepareAssistant(ctx, dir, DefaultModelProfileID)
	defer p.Close()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "account-started"))
		return err == nil
	}, 2*time.Second, 10*time.Millisecond)
	select {
	case <-p.done:
		t.Fatalf("preparation ended before retrieval finished: %v", p.err)
	case <-time.After(host.config.StartupTimeout + 100*time.Millisecond):
	}
	require.NoFileExists(t, filepath.Join(dir, "fake-turn-params.json"))
	snap, err := p.Start(ctx, "answer", nil)
	require.NoError(t, err)
	events, err := host.SubscribeExecution(ctx, snap.ID)
	require.NoError(t, err)
	require.Contains(t, eventTypes(collectEvents(events)), EventOutputDelta)
}

func TestPreparedAssistantBoundsBothStartupPhases(t *testing.T) {
	for _, phase := range []string{"account", "thread"} {
		t.Run(phase, func(t *testing.T) {
			host, root := newFakeSDKHostForProfiles(t, map[string]string{"FAKE_CODEX_STALL": phase})
			host.config.StartupTimeout = time.Second
			dir := newExecutionDir(t, root, "stalled-")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			p := host.PrepareAssistant(ctx, dir, DefaultModelProfileID)
			defer p.Close()
			if phase == "account" {
				select {
				case <-p.done:
				case <-ctx.Done():
					t.Fatal("stalled account check did not time out before activation")
				}
			}
			_, err := p.Start(ctx, "answer", nil)
			require.Error(t, err)
			require.Equal(t, ErrorRuntimeUnavailable, ErrorCode(err))
			require.ErrorContains(t, err, "timed out")
			if phase == "thread" {
				require.FileExists(t, filepath.Join(dir, "thread-started"))
			}
			require.NoFileExists(t, filepath.Join(dir, "fake-turn-params.json"))
			require.Eventually(t, func() bool { return host.Diagnostics().LiveProcessGroups == 0 }, 3*time.Second, 10*time.Millisecond)
		})
	}
}
