package codexruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var episodeNotesSchema = json.RawMessage(`{
	"type":"object",
	"additionalProperties":false,
	"properties":{"episode_notes":{"type":"string"}},
	"required":["episode_notes"]
}`)

func TestWaitForStartAfterExecutionEnded(t *testing.T) {
	host := &ProcessHost{}
	for _, tc := range []struct {
		name    string
		started bool
		status  ExecutionStatus
		code    string
	}{
		{"completed", true, StatusCompleted, ""},
		{"failed after start", true, StatusFailed, ErrorProtocol},
		{"failed before start", false, StatusFailed, ErrorRuntimeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			execution := &managedExecution{
				snapshot: ExecutionSnapshot{ID: "fast", Status: tc.status, ErrorCode: tc.code},
				started:  make(chan struct{}),
				terminal: make(chan struct{}),
			}
			if tc.started {
				close(execution.started)
			}
			close(execution.terminal)

			snapshot, err := host.waitForStart(context.Background(), execution, nil)
			if !tc.started {
				require.Equal(t, tc.code, ErrorCode(err))
				return
			}
			require.NoError(t, err)
			require.Equal(t, execution.snapshot, snapshot)
		})
	}
}

func TestProcessHostConformanceSuccessStreamsAndReplays(t *testing.T) {
	host, workRoot := newHelperHost(t, "success")
	workDir := newExecutionDir(t, workRoot, "success-")

	snapshot, err := host.CreateExecution(context.Background(), ExecutionRequest{
		Kind:             ExecutionKindEpisodeNotes,
		WorkingDirectory: workDir,
		Prompt:           "success",
		OutputSchema:     episodeNotesSchema,
	})
	require.NoError(t, err)
	require.Contains(
		t,
		[]ExecutionStatus{StatusRunning, StatusCompleted},
		snapshot.Status,
	)
	require.Equal(t, "helper-runtime-1", snapshot.RuntimeVersion)

	events, err := host.SubscribeExecution(
		context.Background(),
		snapshot.ID,
	)
	require.NoError(t, err)
	var received []Event
	for event := range events {
		received = append(received, event)
	}
	require.Equal(
		t,
		[]EventType{EventStarted, EventOutputDelta, EventTerminal},
		eventTypes(received),
	)
	for index, event := range received {
		require.Equal(t, snapshot.ID, event.ExecutionID)
		require.Equal(t, uint64(index+1), event.Sequence)
	}

	final, err := host.GetExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)
	require.JSONEq(
		t,
		`{"episode_notes":"# Helper notes"}`,
		string(final.Result),
	)

	replayed, err := host.SubscribeExecution(
		context.Background(),
		snapshot.ID,
	)
	require.NoError(t, err)
	require.Len(t, collectEvents(replayed), 3)
	require.NoError(t, closeHost(t, host))
	require.Equal(t, 0, host.Diagnostics().LiveProcessGroups)
}

func TestProcessHostExecutionToolRestrictionCanOnlyNarrowProfile(t *testing.T) {
	host, workRoot := newHelperHost(t, "from_prompt")

	withoutTools, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindAssistant,
			WorkingDirectory: newExecutionDir(t, workRoot, "no-tools-"),
			Prompt:           "expect_no_tools",
			ToolRestriction: &ToolRestriction{
				Allowed: []ToolCapability{},
			},
		},
	)
	require.NoError(t, err)
	events, err := host.SubscribeExecution(
		context.Background(),
		withoutTools.ID,
	)
	require.NoError(t, err)
	_ = collectEvents(events)
	final, err := host.GetExecution(context.Background(), withoutTools.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)

	withProfileTool, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindAssistant,
			WorkingDirectory: newExecutionDir(t, workRoot, "web-search-"),
			Prompt:           "expect_web_search",
		},
	)
	require.NoError(t, err)
	events, err = host.SubscribeExecution(
		context.Background(),
		withProfileTool.ID,
	)
	require.NoError(t, err)
	_ = collectEvents(events)
	final, err = host.GetExecution(context.Background(), withProfileTool.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)

	_, err = host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "broaden-"),
			Prompt:           "must reject",
			OutputSchema:     episodeNotesSchema,
			ToolRestriction: &ToolRestriction{
				Allowed: []ToolCapability{ToolWebSearch},
			},
		},
	)
	require.Error(t, err)
	require.Equal(t, ErrorInvalidRequest, ErrorCode(err))
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostBoundsTerminalRetention(t *testing.T) {
	host, workRoot := newHelperHost(t, "success")
	host.config.MaxRetainedExecutions = 2

	var completed []ExecutionID
	for index := 0; index < 3; index++ {
		snapshot, err := host.CreateExecution(
			context.Background(),
			ExecutionRequest{
				Kind: ExecutionKindEpisodeNotes,
				WorkingDirectory: newExecutionDir(
					t,
					workRoot,
					fmt.Sprintf("retained-%d-", index),
				),
				Prompt:       "success",
				OutputSchema: episodeNotesSchema,
			},
		)
		require.NoError(t, err)
		events, err := host.SubscribeExecution(
			context.Background(),
			snapshot.ID,
		)
		require.NoError(t, err)
		_ = collectEvents(events)
		final, err := host.GetExecution(context.Background(), snapshot.ID)
		require.NoError(t, err)
		require.Equal(t, StatusCompleted, final.Status)
		completed = append(completed, snapshot.ID)
	}

	require.Equal(t, 2, host.Diagnostics().TrackedExecutions)
	_, err := host.GetExecution(context.Background(), completed[0])
	require.Error(t, err)
	require.Equal(t, ErrorExecutionNotFound, ErrorCode(err))
	for _, executionID := range completed[1:] {
		snapshot, getErr := host.GetExecution(
			context.Background(),
			executionID,
		)
		require.NoError(t, getErr)
		require.Equal(t, StatusCompleted, snapshot.Status)
	}
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostRetainsFastExecutionThroughFirstSubscriberHandoff(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "success")
	host.config.MaxRetainedExecutions = 1
	host.config.ResultReadGrace = time.Second

	first, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "handoff-first-"),
			Prompt:           "success",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)

	for index := 0; index < 2; index++ {
		newer, createErr := host.CreateExecution(
			context.Background(),
			ExecutionRequest{
				Kind: ExecutionKindEpisodeNotes,
				WorkingDirectory: newExecutionDir(
					t,
					workRoot,
					fmt.Sprintf("handoff-newer-%d-", index),
				),
				Prompt:       "success",
				OutputSchema: episodeNotesSchema,
			},
		)
		require.NoError(t, createErr)
		events, subscribeErr := host.SubscribeExecution(
			context.Background(),
			newer.ID,
		)
		require.NoError(t, subscribeErr)
		_ = collectEvents(events)
		_, getErr := host.GetExecution(context.Background(), newer.ID)
		require.NoError(t, getErr)
	}

	events, err := host.SubscribeExecution(context.Background(), first.ID)
	require.NoError(t, err)
	_ = collectEvents(events)
	final, err := host.GetExecution(context.Background(), first.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostEvictsExpiredSubscriberHandoffWithoutLifecycleEvent(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "success")
	host.config.MaxRetainedExecutions = 1
	host.config.ResultReadGrace = 50 * time.Millisecond

	var completed []ExecutionID
	for index := 0; index < 2; index++ {
		snapshot, err := host.CreateExecution(
			context.Background(),
			ExecutionRequest{
				Kind: ExecutionKindEpisodeNotes,
				WorkingDirectory: newExecutionDir(
					t,
					workRoot,
					fmt.Sprintf("handoff-expiry-%d-", index),
				),
				Prompt:       "success",
				OutputSchema: episodeNotesSchema,
			},
		)
		require.NoError(t, err)
		completed = append(completed, snapshot.ID)
	}

	require.Eventually(t, func() bool {
		return host.Diagnostics().TrackedExecutions == 1
	}, time.Second, 10*time.Millisecond)
	_, err := host.GetExecution(context.Background(), completed[0])
	require.Error(t, err)
	require.Equal(t, ErrorExecutionNotFound, ErrorCode(err))
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostRetainsTerminalExecutionForActiveSubscriberResultRead(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "success")
	host.config.MaxRetainedExecutions = 1
	host.config.SubscriberBufferSize = 1
	host.config.ResultReadGrace = time.Second

	longRunning, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "consumer-"),
			Prompt:           "success",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	longEvents, err := host.SubscribeExecution(
		context.Background(),
		longRunning.ID,
	)
	require.NoError(t, err)

	for index := 0; index < 2; index++ {
		snapshot, createErr := host.CreateExecution(
			context.Background(),
			ExecutionRequest{
				Kind: ExecutionKindEpisodeNotes,
				WorkingDirectory: newExecutionDir(
					t,
					workRoot,
					fmt.Sprintf("newer-%d-", index),
				),
				Prompt:       "success",
				OutputSchema: episodeNotesSchema,
			},
		)
		require.NoError(t, createErr)
		events, subscribeErr := host.SubscribeExecution(
			context.Background(),
			snapshot.ID,
		)
		require.NoError(t, subscribeErr)
		_ = collectEvents(events)
		_, getErr := host.GetExecution(context.Background(), snapshot.ID)
		require.NoError(t, getErr)
	}

	_, err = host.execution(longRunning.ID)
	require.NoError(t, err)
	_ = collectEvents(longEvents)
	final, err := host.GetExecution(context.Background(), longRunning.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)
	require.JSONEq(
		t,
		`{"episode_notes":"# Helper notes"}`,
		string(final.Result),
	)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostEvictsExpiredResultLeaseWithoutNewLifecycleEvent(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "success")
	host.config.MaxRetainedExecutions = 1
	host.config.ResultReadGrace = 50 * time.Millisecond

	var completed []ExecutionID
	for index := 0; index < 2; index++ {
		snapshot, err := host.CreateExecution(
			context.Background(),
			ExecutionRequest{
				Kind: ExecutionKindEpisodeNotes,
				WorkingDirectory: newExecutionDir(
					t,
					workRoot,
					fmt.Sprintf("lease-%d-", index),
				),
				Prompt:       "success",
				OutputSchema: episodeNotesSchema,
			},
		)
		require.NoError(t, err)
		events, err := host.SubscribeExecution(
			context.Background(),
			snapshot.ID,
		)
		require.NoError(t, err)
		_ = collectEvents(events)
		completed = append(completed, snapshot.ID)
	}

	require.Eventually(t, func() bool {
		return host.Diagnostics().TrackedExecutions == 1
	}, time.Second, 10*time.Millisecond)
	_, err := host.GetExecution(context.Background(), completed[0])
	require.Error(t, err)
	require.Equal(t, ErrorExecutionNotFound, ErrorCode(err))
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostFailsClosedOnIdentityOrderingAndProtocolConflicts(
	t *testing.T,
) {
	scenarios := []string{
		"wrong_identity",
		"missing_identity",
		"out_of_order",
		"malformed",
		"no_terminal",
		"terminal_then_invalid",
		"terminal_hang",
	}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			host, workRoot := newHelperHost(t, scenario)
			snapshot, err := host.CreateExecution(
				context.Background(),
				ExecutionRequest{
					Kind:             ExecutionKindEpisodeNotes,
					WorkingDirectory: newExecutionDir(t, workRoot, scenario+"-"),
					Prompt:           scenario,
					OutputSchema:     episodeNotesSchema,
				},
			)
			if err != nil {
				require.Equal(t, ErrorProtocol, ErrorCode(err))
			} else {
				events, subscribeErr := host.SubscribeExecution(
					context.Background(),
					snapshot.ID,
				)
				require.NoError(t, subscribeErr)
				_ = collectEvents(events)
				final, getErr := host.GetExecution(
					context.Background(),
					snapshot.ID,
				)
				require.NoError(t, getErr)
				require.Equal(t, StatusFailed, final.Status)
				require.Equal(t, ErrorProtocol, final.ErrorCode)
			}
			require.NoError(t, closeHost(t, host))
			require.Equal(t, 0, host.Diagnostics().LiveProcessGroups)
		})
	}
}

func TestProcessHostNativeCancellationAndTargetIsolation(t *testing.T) {
	host, workRoot := newHelperHost(t, "from_prompt")
	blockingDir := newExecutionDir(t, workRoot, "blocking-")
	successDir := newExecutionDir(t, workRoot, "success-")

	blocking, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: blockingDir,
			Prompt:           "block",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)

	var success ExecutionSnapshot
	var successErr error
	var waitGroup sync.WaitGroup
	waitGroup.Add(1)
	go func() {
		defer waitGroup.Done()
		success, successErr = host.CreateExecution(
			context.Background(),
			ExecutionRequest{
				Kind:             ExecutionKindEpisodeNotes,
				WorkingDirectory: successDir,
				Prompt:           "success",
				OutputSchema:     episodeNotesSchema,
			},
		)
	}()

	cancelled, err := host.CancelExecution(
		context.Background(),
		blocking.ID,
	)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, cancelled.Status)
	require.Equal(t, CancellationNativeInterrupt, cancelled.Method)
	waitGroup.Wait()
	require.NoError(t, successErr)

	successEvents, err := host.SubscribeExecution(
		context.Background(),
		success.ID,
	)
	require.NoError(t, err)
	_ = collectEvents(successEvents)
	successFinal, err := host.GetExecution(context.Background(), success.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, successFinal.Status)

	blockingFinal, err := host.GetExecution(context.Background(), blocking.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, blockingFinal.Status)
	require.Equal(
		t,
		CancellationNativeInterrupt,
		blockingFinal.CancellationMethod,
	)
	require.NoError(t, closeHost(t, host))
	require.Equal(t, 0, host.Diagnostics().LiveProcessGroups)
}

func TestProcessHostEscalatesOnlyTargetProcessGroupAndReapsChildren(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "ignore_cancel")
	workDir := newExecutionDir(t, workRoot, "fallback-")
	snapshot, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: workDir,
			Prompt:           "ignore",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	childPID := waitForChildPID(t, filepath.Join(workDir, "child.pid"))

	cancelled, err := host.CancelExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, cancelled.Status)
	require.Contains(
		t,
		[]CancellationMethod{CancellationSIGTERM, CancellationSIGKILL},
		cancelled.Method,
	)
	require.Eventually(t, func() bool {
		err := syscall.Kill(childPID, 0)
		return errors.Is(err, syscall.ESRCH)
	}, 3*time.Second, 20*time.Millisecond)
	require.NoError(t, closeHost(t, host))
	require.Equal(t, 0, host.Diagnostics().LiveProcessGroups)
}

func TestProcessHostNativeAckEscalatesThroughSIGTERMGraceBeforeSIGKILL(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "ack_ignore_term")
	terminateTimeout := 150 * time.Millisecond
	host.config.TerminateTimeout = terminateTimeout
	workDir := newExecutionDir(t, workRoot, "ack-fallback-")
	snapshot, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: workDir,
			Prompt:           "ack then ignore termination",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)

	startedAt := time.Now()
	cancelled, err := host.CancelExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, cancelled.Status)
	require.Equal(t, CancellationSIGKILL, cancelled.Method)
	require.GreaterOrEqual(t, time.Since(startedAt), 2*terminateTimeout)
	require.FileExists(t, filepath.Join(workDir, "sigterm.received"))
	require.Equal(t, 0, host.Diagnostics().LiveProcessGroups)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostCallerDeadlineDoesNotStopTargetedCancellationCleanup(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "ignore_cancel")
	host.config.NativeCancelTimeout = 200 * time.Millisecond
	workDir := newExecutionDir(t, workRoot, "cancel-deadline-")
	snapshot, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: workDir,
			Prompt:           "ignore",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	childPID := waitForChildPID(t, filepath.Join(workDir, "child.pid"))

	cancelCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	_, err = host.CancelExecution(cancelCtx, snapshot.ID)
	cancel()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Eventually(t, func() bool {
		childErr := syscall.Kill(childPID, 0)
		return errors.Is(childErr, syscall.ESRCH) &&
			host.Diagnostics().ActiveExecutions == 0 &&
			host.Diagnostics().LiveProcessGroups == 0
	}, 3*time.Second, 20*time.Millisecond)
	final, err := host.GetExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, final.Status)
	require.Contains(
		t,
		[]CancellationMethod{CancellationSIGTERM, CancellationSIGKILL},
		final.CancellationMethod,
	)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostCancelRequestWithoutAckOrSupervisorSignalFailsProtocol(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "cancel_then_exit")
	snapshot, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "cancel-crash-"),
			Prompt:           "crash after cancel",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)

	cancelled, err := host.CancelExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, StatusFailed, cancelled.Status)
	require.Equal(t, CancellationNone, cancelled.Method)
	final, err := host.GetExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, StatusFailed, final.Status)
	require.Equal(t, ErrorProtocol, final.ErrorCode)
	require.Equal(t, CancellationNone, final.CancellationMethod)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostFailedCancelWriteDoesNotRecordUndeliveredSignal(
	t *testing.T,
) {
	host, _ := newHelperHost(t, "success")
	readPipe, writePipe, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, readPipe.Close())
	t.Cleanup(func() {
		_ = writePipe.Close()
	})

	executionID := ExecutionID("cancel-write-race")
	processDone := make(chan struct{})
	execution := &managedExecution{
		snapshot: ExecutionSnapshot{
			ID:                 executionID,
			Status:             StatusRunning,
			CancellationMethod: CancellationNone,
		},
		stdin:       writePipe,
		pid:         1 << 30,
		nativeAck:   make(chan struct{}),
		processDone: processDone,
		cancelDone:  make(chan struct{}),
	}
	host.mu.Lock()
	host.executions[executionID] = execution
	host.mu.Unlock()

	go func() {
		time.Sleep(20 * time.Millisecond)
		execution.mu.Lock()
		execution.snapshot.Status = StatusFailed
		execution.snapshot.ErrorCode = ErrorProtocol
		execution.processClosed = true
		close(processDone)
		execution.mu.Unlock()
	}()

	cancelled, err := host.CancelExecution(context.Background(), executionID)
	require.NoError(t, err)
	require.Equal(t, StatusFailed, cancelled.Status)
	require.Equal(t, CancellationNone, cancelled.Method)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostCloseDeadlineStillKillsAndReapsTargetProcessGroup(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "ignore_cancel")
	workDir := newExecutionDir(t, workRoot, "close-deadline-")
	_, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: workDir,
			Prompt:           "ignore",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	childPID := waitForChildPID(t, filepath.Join(workDir, "child.pid"))

	closeCtx, cancel := context.WithTimeout(
		context.Background(),
		50*time.Millisecond,
	)
	err = host.Close(closeCtx)
	cancel()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Eventually(t, func() bool {
		childErr := syscall.Kill(childPID, 0)
		return errors.Is(childErr, syscall.ESRCH) &&
			host.Diagnostics().LiveProcessGroups == 0
	}, 3*time.Second, 20*time.Millisecond)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostBoundsInitialFrameWriteByStartupTimeout(t *testing.T) {
	host, workRoot := newHelperHost(t, "no_read")
	host.config.StartupTimeout = 100 * time.Millisecond
	startedAt := time.Now()

	_, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "blocked-write-"),
			Prompt:           strings.Repeat("x", 1<<20),
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.Error(t, err)
	require.Equal(t, ErrorRuntimeUnavailable, ErrorCode(err))
	require.Less(t, time.Since(startedAt), time.Second)
	require.Eventually(t, func() bool {
		return host.Diagnostics().LiveProcessGroups == 0
	}, 3*time.Second, 20*time.Millisecond)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostRejectsOversizedEncodedFrameBeforeProcessLaunch(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "success")
	host.config.MaxPromptBytes = 1024
	host.config.MaxFrameBytes = 512

	_, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "encoded-limit-"),
			Prompt:           strings.Repeat("\"", 400),
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.Error(t, err)
	require.Equal(t, ErrorInvalidRequest, ErrorCode(err))
	require.Equal(t, 0, host.Diagnostics().TrackedExecutions)
	require.Equal(t, 0, host.Diagnostics().LiveProcessGroups)
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostPreflightRejectsMissingCapabilitiesAndEscapedWorkdir(
	t *testing.T,
) {
	host, workRoot := newHelperHost(t, "success")
	validDir := newExecutionDir(t, workRoot, "valid-")

	_, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:                 ExecutionKindEpisodeNotes,
			WorkingDirectory:     validDir,
			Prompt:               "success",
			OutputSchema:         episodeNotesSchema,
			RequiredCapabilities: []string{"lark-minutes"},
		},
	)
	require.Error(t, err)
	require.Equal(t, ErrorRuntimeUnavailable, ErrorCode(err))

	outside := t.TempDir()
	_, err = host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: outside,
			Prompt:           "success",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.Error(t, err)
	require.Equal(t, ErrorInvalidRequest, ErrorCode(err))
	require.NoError(t, closeHost(t, host))
}

func TestPythonSDKHostUsesStableRestrictedConfiguration(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not available")
	}
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	packageDir := filepath.Dir(currentFile)
	script := filepath.Join(packageDir, "runtime_host.py")
	fakeSDK := filepath.Join(packageDir, "testdata", "fake_sdk")
	workRoot := t.TempDir()
	t.Setenv("https_proxy", "http://127.0.0.1:9999")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9998")
	environment, isolatedTempRoot := fakeSDKEnvironment(t, fakeSDK, nil)
	host, err := NewProcessHost(ProcessHostConfig{
		Command:             []string{python, script},
		WorkRoot:            workRoot,
		testEnvironment:     environment,
		StartupTimeout:      3 * time.Second,
		NativeCancelTimeout: 500 * time.Millisecond,
		TerminateTimeout:    500 * time.Millisecond,
		KillTimeout:         500 * time.Millisecond,
	})
	require.NoError(t, err)

	completed, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "python-success-"),
			Prompt:           "SUCCESS",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	events, err := host.SubscribeExecution(context.Background(), completed.ID)
	require.NoError(t, err)
	require.Contains(t, eventTypes(collectEvents(events)), EventOutputDelta)
	final, err := host.GetExecution(context.Background(), completed.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)
	require.Equal(
		t,
		"sdk/0.172.0;runtime/0.172.0 (Mac OS 26.6.1; arm64) "+
			"unknown (codex_python_sdk; 0.172.0)",
		final.RuntimeVersion,
	)

	assistant, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindAssistant,
			WorkingDirectory: newExecutionDir(t, workRoot, "python-assistant-"),
			Prompt:           "Answer using the supplied episode context.",
		},
	)
	require.NoError(t, err)
	assistantEvents, err := host.SubscribeExecution(
		context.Background(),
		assistant.ID,
	)
	require.NoError(t, err)
	require.Contains(t, eventTypes(collectEvents(assistantEvents)), EventOutputDelta)
	assistantFinal, err := host.GetExecution(context.Background(), assistant.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, assistantFinal.Status)
	require.JSONEq(
		t,
		`{"text":"Plain assistant answer."}`,
		string(assistantFinal.Result),
	)

	blocked, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "python-cancel-"),
			Prompt:           "BLOCK_UNTIL_CANCEL",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	cancelled, err := host.CancelExecution(context.Background(), blocked.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, cancelled.Status)
	require.Equal(t, CancellationNativeInterrupt, cancelled.Method)

	toolDir := newExecutionDir(t, workRoot, "python-tool-")
	toolExecution, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: toolDir,
			Prompt:           "TOOL_VIOLATION",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	toolEvents, err := host.SubscribeExecution(
		context.Background(),
		toolExecution.ID,
	)
	require.NoError(t, err)
	_ = collectEvents(toolEvents)
	toolFinal, err := host.GetExecution(
		context.Background(),
		toolExecution.ID,
	)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, toolFinal.Status)
	_, err = os.Stat(filepath.Join(toolDir, "forbidden-tool-dispatched"))
	require.ErrorIs(t, err, os.ErrNotExist)

	forcedToolExecution, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind: ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(
				t,
				workRoot,
				"python-forced-tool-",
			),
			Prompt:       "FORCED_TOOL_EVENT",
			OutputSchema: episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	forcedToolEvents, err := host.SubscribeExecution(
		context.Background(),
		forcedToolExecution.ID,
	)
	require.NoError(t, err)
	_ = collectEvents(forcedToolEvents)
	forcedToolFinal, err := host.GetExecution(
		context.Background(),
		forcedToolExecution.ID,
	)
	require.NoError(t, err)
	require.Equal(t, StatusFailed, forcedToolFinal.Status)
	require.Equal(t, ErrorCapabilityDenied, forcedToolFinal.ErrorCode)

	forcedTermination, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind: ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(
				t,
				workRoot,
				"python-forced-termination-",
			),
			Prompt:       "HANG_FOR_SIGKILL",
			OutputSchema: episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	host.mu.RLock()
	forcedExecution := host.executions[forcedTermination.ID]
	host.mu.RUnlock()
	require.NotNil(t, forcedExecution)
	runtimeHome := forcedExecution.runtimeHome
	require.DirExists(t, runtimeHome)
	_, err = os.Lstat(filepath.Join(runtimeHome, "auth.json"))
	require.NoError(t, err)

	forcedCancellation, err := host.CancelExecution(
		context.Background(),
		forcedTermination.ID,
	)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, forcedCancellation.Status)
	require.Equal(t, CancellationSIGKILL, forcedCancellation.Method)
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(runtimeHome)
		return errors.Is(statErr, os.ErrNotExist)
	}, 2*time.Second, 20*time.Millisecond)

	require.NoError(t, closeHost(t, host))
	require.Equal(t, 0, host.Diagnostics().LiveProcessGroups)
	entries, err := os.ReadDir(isolatedTempRoot)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestProcessHostRejectsEnvironmentOutsideAllowlist(t *testing.T) {
	_, err := NewProcessHost(ProcessHostConfig{
		Command:  []string{os.Args[0]},
		WorkRoot: t.TempDir(),
		Environment: map[string]string{
			"OPENAI_API_KEY": "must-not-reach-runtime",
		},
	})
	require.Error(t, err)
	require.Equal(t, ErrorInvalidRequest, ErrorCode(err))
}

func TestProcessHostRejectsInvalidHTTPSProxy(t *testing.T) {
	for _, proxy := range []string{
		"127.0.0.1:7890",
		"socks5://127.0.0.1:7890",
		"http://user:secret@127.0.0.1:7890",
		"http://127.0.0.1:7890/path",
		"http://127.0.0.1:7890?secret=token",
	} {
		_, err := NewProcessHost(ProcessHostConfig{
			Command:    []string{os.Args[0]},
			WorkRoot:   t.TempDir(),
			HTTPSProxy: proxy,
		})
		require.Error(t, err)
		require.Equal(t, ErrorInvalidRequest, ErrorCode(err))
		require.NotContains(t, err.Error(), proxy)
	}
}

func TestPythonSDKHostUsesExplicitHTTPSProxy(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not available")
	}
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	dir := filepath.Dir(currentFile)
	workRoot := t.TempDir()
	const proxy = "http://127.0.0.1:7890"
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9998")
	environment, _ := fakeSDKEnvironment(t, filepath.Join(dir, "testdata", "fake_sdk"), map[string]string{
		"FAKE_EXPECT_HTTPS_PROXY": proxy,
	})
	host, err := NewProcessHost(ProcessHostConfig{
		Command:         []string{python, filepath.Join(dir, "runtime_host.py")},
		WorkRoot:        workRoot,
		HTTPSProxy:      proxy,
		testEnvironment: environment,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeHost(t, host)) })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	running, err := host.CreateExecution(ctx, ExecutionRequest{
		Kind:             ExecutionKindEpisodeNotes,
		WorkingDirectory: newExecutionDir(t, workRoot, "proxy-"),
		Prompt:           "SUCCESS",
		OutputSchema:     episodeNotesSchema,
	})
	require.NoError(t, err)
	events, err := host.SubscribeExecution(ctx, running.ID)
	require.NoError(t, err)
	require.Contains(t, eventTypes(collectEvents(events)), EventOutputDelta)
	final, err := host.GetExecution(ctx, running.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)
}

func TestProcessHostResolvesRelativeExecutableBeforeExecutionDirectory(
	t *testing.T,
) {
	currentDirectory, err := os.Getwd()
	require.NoError(t, err)
	relativeExecutable, err := filepath.Rel(currentDirectory, os.Args[0])
	require.NoError(t, err)
	if !strings.Contains(relativeExecutable, string(os.PathSeparator)) {
		relativeExecutable = "." +
			string(os.PathSeparator) +
			relativeExecutable
	}
	workRoot := t.TempDir()
	host, err := NewProcessHost(ProcessHostConfig{
		Command: []string{
			relativeExecutable,
			"-test.run=^TestProcessHostHelper$",
		},
		WorkRoot: workRoot,
		testEnvironment: map[string]string{
			"GO_WANT_RUNTIME_HELPER":  "1",
			"GORACE":                  "atexit_sleep_ms=0",
			"PATH":                    os.Getenv("PATH"),
			"RUNTIME_HELPER_SCENARIO": "success",
		},
	})
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(host.config.Command[0]))

	snapshot, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind: ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(
				t,
				workRoot,
				"relative-command-",
			),
			Prompt:       "success",
			OutputSchema: episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	events, err := host.SubscribeExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	_ = collectEvents(events)
	final, err := host.GetExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)
	require.NoError(t, closeHost(t, host))
}

func TestPythonSDKHostRejectsMismatchedRuntimeVersion(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not available")
	}
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	packageDir := filepath.Dir(currentFile)
	fakeSDK := filepath.Join(packageDir, "testdata", "fake_sdk")
	workRoot := t.TempDir()
	environment, _ := fakeSDKEnvironment(t, fakeSDK, map[string]string{
		"FAKE_CODEX_RUNTIME_VERSION": "0.173.0",
	})
	host, err := NewProcessHost(ProcessHostConfig{
		Command: []string{
			python,
			filepath.Join(packageDir, "runtime_host.py"),
		},
		WorkRoot:        workRoot,
		testEnvironment: environment,
		StartupTimeout:  3 * time.Second,
	})
	require.NoError(t, err)

	_, err = host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "bad-version-"),
			Prompt:           "SUCCESS",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.Error(t, err)
	require.Equal(t, ErrorRuntimeUnavailable, ErrorCode(err))
	require.NoError(t, closeHost(t, host))
}

func TestPythonSDKHostFailsPreflightWhenAuthenticationIsMissing(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not available")
	}
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	packageDir := filepath.Dir(currentFile)
	workRoot := t.TempDir()
	environment, _ := fakeSDKEnvironment(
		t,
		filepath.Join(packageDir, "testdata", "fake_sdk"),
		map[string]string{"FAKE_CODEX_UNAUTH": "1"},
	)
	host, err := NewProcessHost(ProcessHostConfig{
		Command: []string{
			python,
			filepath.Join(packageDir, "runtime_host.py"),
		},
		WorkRoot:        workRoot,
		testEnvironment: environment,
		StartupTimeout:  3 * time.Second,
	})
	require.NoError(t, err)
	_, err = host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "unauth-"),
			Prompt:           "SUCCESS",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.Error(t, err)
	require.Equal(t, ErrorAuthentication, ErrorCode(err))
	require.NoError(t, closeHost(t, host))
}

func TestPythonSDKHostUsesCompletedAgentMessageWhenNoDelta(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not available")
	}
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	packageDir := filepath.Dir(currentFile)
	fakeSDK := filepath.Join(packageDir, "testdata", "fake_sdk")
	workRoot := t.TempDir()
	environment, _ := fakeSDKEnvironment(t, fakeSDK, nil)
	host, err := NewProcessHost(ProcessHostConfig{
		Command: []string{
			python,
			filepath.Join(packageDir, "runtime_host.py"),
		},
		WorkRoot:        workRoot,
		testEnvironment: environment,
		StartupTimeout:  3 * time.Second,
	})
	require.NoError(t, err)

	snapshot, err := host.CreateExecution(
		context.Background(),
		ExecutionRequest{
			Kind:             ExecutionKindEpisodeNotes,
			WorkingDirectory: newExecutionDir(t, workRoot, "item-completed-only-"),
			Prompt:           "ITEM_COMPLETED_ONLY",
			OutputSchema:     episodeNotesSchema,
		},
	)
	require.NoError(t, err)
	events, err := host.SubscribeExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	_ = collectEvents(events)
	final, err := host.GetExecution(context.Background(), snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, final.Status)
	require.JSONEq(t, `{"episode_notes":"# Fake episode notes"}`, string(final.Result))
	require.NoError(t, closeHost(t, host))
}

func TestProcessHostHelper(t *testing.T) {
	if os.Getenv("GO_WANT_RUNTIME_HELPER") != "1" {
		return
	}
	helperRuntimeMain()
	os.Exit(0)
}

func helperRuntimeMain() {
	scenario := os.Getenv("RUNTIME_HELPER_SCENARIO")
	if scenario == "no_read" {
		select {}
	}
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		os.Exit(2)
	}
	var request executeFrame
	if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
		os.Exit(2)
	}
	if scenario == "from_prompt" {
		scenario = request.Prompt
	}
	write := func(frame runtimeFrame) {
		payload, _ := json.Marshal(frame)
		_, _ = fmt.Fprintln(os.Stdout, string(payload))
	}
	base := runtimeFrame{
		ProtocolVersion: ProtocolVersion,
		ExecutionID:     request.ExecutionID,
	}
	switch scenario {
	case "success":
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		base.Sequence = 2
		base.Type = "output_delta"
		base.RuntimeVersion = ""
		base.Text = `{"episode_notes":"# Helper notes"}`
		write(base)
		base.Sequence = 3
		base.Type = "terminal"
		base.Text = ""
		base.Status = StatusCompleted
		base.Result = json.RawMessage(`{"episode_notes":"# Helper notes"}`)
		write(base)
	case "expect_no_tools", "expect_web_search":
		wantTools := []ToolCapability{}
		if scenario == "expect_web_search" {
			wantTools = []ToolCapability{ToolWebSearch}
		}
		matches := len(wantTools) == len(request.AllowedTools)
		for index := range wantTools {
			matches = matches && wantTools[index] == request.AllowedTools[index]
		}
		if !matches {
			os.Exit(2)
		}
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		base.Sequence = 2
		base.Type = "output_delta"
		base.RuntimeVersion = ""
		base.Text = "ok"
		write(base)
		base.Sequence = 3
		base.Type = "terminal"
		base.Text = ""
		base.Status = StatusCompleted
		base.Result = json.RawMessage(`{"text":"ok"}`)
		write(base)
	case "block":
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		if !scanner.Scan() {
			os.Exit(2)
		}
		base.Sequence = 2
		base.Type = "cancel_ack"
		base.RuntimeVersion = ""
		base.CancellationMethod = CancellationNativeInterrupt
		write(base)
		base.Sequence = 3
		base.Type = "terminal"
		base.CancellationMethod = ""
		base.Status = StatusCancelled
		write(base)
	case "wrong_identity":
		base.Sequence = 1
		base.ExecutionID = "conflicting-execution"
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
	case "missing_identity":
		base.Sequence = 1
		base.ExecutionID = ""
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
	case "out_of_order":
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		base.Sequence = 3
		base.Type = "output_delta"
		base.Text = "skipped sequence"
		base.RuntimeVersion = ""
		write(base)
	case "progress_ok":
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		base.Sequence++
		base.Type = "progress"
		base.Progress = &Progress{
			ActivityID:  "a1",
			Ordinal:     1,
			Category:    CategoryWebSearch,
			State:       ProgressStarted,
			DisplayText: "contract topic",
			Metadata: map[string]string{
				"candidate_domains": "a.example.com",
			},
		}
		write(base)
		base.Sequence++
		base.Progress.State = ProgressUpdated
		base.Progress.ElapsedMS = 120
		write(base)
		base.Sequence++
		base.Progress.State = ProgressCompleted
		base.Progress.ElapsedMS = 240
		base.Progress.Metadata = map[string]string{
			"candidate_domains": "a.example.com b.example.org",
			"candidate_count":   "2",
		}
		write(base)
		base.Sequence++
		base.Progress = &Progress{
			ActivityID:  "a2",
			Ordinal:     2,
			Category:    CategoryReasoning,
			State:       ProgressStarted,
			DisplayText: "bounded summary",
		}
		write(base)
		base.Sequence++
		base.Type = "output_delta"
		base.Progress = nil
		base.Text = `{"episode_notes":"# Helper notes"}`
		write(base)
		base.Sequence++
		base.Type = "terminal"
		base.Text = ""
		base.Status = StatusCompleted
		base.Result = json.RawMessage(`{"episode_notes":"# Helper notes"}`)
		write(base)
	case "progress_violation_flow":
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		violation := request.Prompt
		writeProgress := func(progress *Progress) {
			base.Sequence++
			base.Type = "progress"
			base.Text = ""
			base.Status = ""
			base.Result = nil
			base.Progress = progress
			write(base)
		}
		switch violation {
		case "duplicate_start":
			writeProgress(progressViolation(""))
			writeProgress(progressViolation(""))
		case "update_after_closed":
			closed := progressViolation("")
			closed.State = ProgressCompleted
			writeProgress(closed)
			writeProgress(progressViolation("update_unknown_activity"))
		case "progress_after_terminal":
			writeProgress(progressViolation(""))
			base.Sequence++
			base.Type = "terminal"
			base.Progress = nil
			base.Status = StatusCompleted
			base.Result = json.RawMessage(
				`{"episode_notes":"# Helper notes"}`,
			)
			write(base)
			writeProgress(progressViolation(""))
		case "progress_carries_text":
			progress := progressViolation("")
			base.Sequence++
			base.Type = "progress"
			base.Text = "legacy text on a progress frame"
			base.Status = ""
			base.Result = nil
			base.Progress = progress
			write(base)
		default:
			writeProgress(progressViolation(violation))
		}
	case "malformed":
		_, _ = fmt.Fprintln(os.Stdout, "{not-json")
	case "no_terminal":
		return
	case "terminal_then_invalid":
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		base.Sequence = 2
		base.Type = "terminal"
		base.RuntimeVersion = ""
		base.Status = StatusCompleted
		base.Result = json.RawMessage(`{"episode_notes":"# Helper notes"}`)
		write(base)
		base.Sequence = 3
		base.Type = "output_delta"
		base.Status = ""
		base.Result = nil
		base.Text = "late output"
		write(base)
	case "terminal_hang":
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		base.Sequence = 2
		base.Type = "terminal"
		base.RuntimeVersion = ""
		base.Status = StatusCompleted
		base.Result = json.RawMessage(`{"episode_notes":"# Helper notes"}`)
		write(base)
		select {}
	case "ignore_cancel":
		signalIgnoreTermination()
		child := exec.Command("sleep", "30")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		_ = os.WriteFile(
			filepath.Join(request.WorkingDirectory, "child.pid"),
			[]byte(fmt.Sprintf("%d", child.Process.Pid)),
			0o600,
		)
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		_ = scanner.Scan()
		select {}
	case "ack_ignore_term":
		terminationSignals := make(chan os.Signal, 1)
		signal.Notify(terminationSignals, syscall.SIGTERM)
		go func() {
			<-terminationSignals
			_ = os.WriteFile(
				filepath.Join(request.WorkingDirectory, "sigterm.received"),
				[]byte("received"),
				0o600,
			)
		}()
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		if !scanner.Scan() {
			os.Exit(2)
		}
		base.Sequence = 2
		base.Type = "cancel_ack"
		base.RuntimeVersion = ""
		base.CancellationMethod = CancellationNativeInterrupt
		write(base)
		select {}
	case "cancel_then_exit":
		base.Sequence = 1
		base.Type = "ready"
		base.RuntimeVersion = "helper-runtime-1"
		write(base)
		if !scanner.Scan() {
			os.Exit(2)
		}
		os.Exit(3)
	default:
		os.Exit(2)
	}
}

func signalIgnoreTermination() {
	signalIgnore(syscall.SIGTERM)
}

// progressViolation builds one invalid progress payload per scenario name so
// the module's fail-closed validation can be exercised end to end.
func progressViolation(scenario string) *Progress {
	oversized := strings.Repeat("长", maxProgressTextRunes+1)
	basic := func() *Progress {
		return &Progress{
			ActivityID:  "a1",
			Ordinal:     1,
			Category:    CategoryWebSearch,
			State:       ProgressStarted,
			DisplayText: "topic",
		}
	}
	switch scenario {
	case "update_unknown_activity":
		progress := basic()
		progress.State = ProgressUpdated
		return progress
	case "complete_unknown_activity":
		progress := basic()
		progress.State = ProgressCompleted
		return progress
	case "duplicate_start":
		return basic()
	case "ordinal_gap":
		progress := basic()
		progress.Ordinal = 2
		return progress
	case "invalid_state":
		progress := basic()
		progress.State = ProgressState("running")
		return progress
	case "invalid_category":
		progress := basic()
		progress.Category = ProgressCategory("shell")
		return progress
	case "oversized_text":
		progress := basic()
		progress.DisplayText = oversized
		return progress
	case "too_many_metadata":
		progress := basic()
		progress.Metadata = make(map[string]string, maxProgressMetadata+1)
		for index := 0; index <= maxProgressMetadata; index++ {
			key := fmt.Sprintf("key-%02d", index)
			progress.Metadata[key] = "value"
		}
		return progress
	case "oversized_metadata_value":
		progress := basic()
		progress.Metadata = map[string]string{
			"candidate_domains": strings.Repeat("v", maxMetadataValueRunes+1),
		}
		return progress
	case "empty_activity_id":
		progress := basic()
		progress.ActivityID = ""
		return progress
	case "zero_ordinal":
		progress := basic()
		progress.Ordinal = 0
		return progress
	default:
		return basic()
	}
}

func fakeSDKEnvironment(
	t *testing.T,
	fakeSDK string,
	extra map[string]string,
) (map[string]string, string) {
	t.Helper()
	sourceCodexHome := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(sourceCodexHome, "auth.json"),
		[]byte("{}"),
		0o600,
	))
	isolatedTempRoot := t.TempDir()
	environment := map[string]string{
		"CODEX_HOME":              sourceCodexHome,
		"PATH":                    os.Getenv("PATH"),
		"PYTHONDONTWRITEBYTECODE": "1",
		"PYTHONPATH":              fakeSDK,
		"TMPDIR":                  isolatedTempRoot,
	}
	for name, value := range extra {
		environment[name] = value
	}
	return environment, isolatedTempRoot
}

func newHelperHost(
	t *testing.T,
	scenario string,
) (*ProcessHost, string) {
	t.Helper()
	workRoot := t.TempDir()
	host, err := NewProcessHost(ProcessHostConfig{
		Command: []string{
			os.Args[0],
			"-test.run=^TestProcessHostHelper$",
		},
		WorkRoot: workRoot,
		testEnvironment: map[string]string{
			"GO_WANT_RUNTIME_HELPER":  "1",
			"GORACE":                  "atexit_sleep_ms=0",
			"PATH":                    os.Getenv("PATH"),
			"RUNTIME_HELPER_SCENARIO": scenario,
		},
		StartupTimeout:      2 * time.Second,
		NativeCancelTimeout: 500 * time.Millisecond,
		TerminateTimeout:    500 * time.Millisecond,
		KillTimeout:         2 * time.Second,
		PostExitGrace:       50 * time.Millisecond,
	})
	require.NoError(t, err)
	return host, workRoot
}

func newExecutionDir(
	t *testing.T,
	workRoot string,
	prefix string,
) string {
	t.Helper()
	path, err := os.MkdirTemp(workRoot, prefix)
	require.NoError(t, err)
	return path
}

func eventTypes(events []Event) []EventType {
	types := make([]EventType, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

func collectEvents(events <-chan Event) []Event {
	var collected []Event
	for event := range events {
		collected = append(collected, event)
	}
	return collected
}

func waitForChildPID(t *testing.T, path string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		payload, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		_, err = fmt.Sscanf(strings.TrimSpace(string(payload)), "%d", &pid)
		return err == nil && pid > 0
	}, 2*time.Second, 20*time.Millisecond)
	return pid
}

func closeHost(t *testing.T, host *ProcessHost) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return host.Close(ctx)
}
