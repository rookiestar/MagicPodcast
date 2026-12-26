package codexruntime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	runtimeHomeEnvironment  = "MAGICPODCAST_CODEX_RUNTIME_HOME"
	runtimeProxyEnvironment = "MAGICPODCAST_CODEX_HTTPS_PROXY"
	runtimeHomePrefix       = "magicpodcast-codex-"

	defaultStartupTimeout   = 20 * time.Second
	defaultNativeCancelWait = 3 * time.Second
	defaultTerminateWait    = 2 * time.Second
	defaultKillWait         = 2 * time.Second
	defaultPostExitGrace    = 250 * time.Millisecond
	defaultMaxFrameBytes    = 8 << 20
	defaultMaxEventBytes    = 8 << 20
	defaultMaxEvents        = 4096
	defaultMaxPromptBytes   = 4 << 20
	defaultMaxSchemaBytes   = 256 << 10
	defaultMaxResultBytes   = 2 << 20
	defaultSubscriberBuffer = 16
	defaultMaxRetained      = 256
	defaultResultReadGrace  = 30 * time.Second
)

type ProcessHostConfig struct {
	Command               []string
	WorkRoot              string
	HTTPSProxy            string
	Profiles              map[ExecutionKind]Profile
	Capabilities          map[string]string
	Environment           map[string]string
	testEnvironment       map[string]string
	StartupTimeout        time.Duration
	NativeCancelTimeout   time.Duration
	TerminateTimeout      time.Duration
	KillTimeout           time.Duration
	PostExitGrace         time.Duration
	MaxFrameBytes         int
	MaxEventBytes         int
	MaxEvents             int
	MaxPromptBytes        int
	MaxSchemaBytes        int
	MaxResultBytes        int
	SubscriberBufferSize  int
	MaxRetainedExecutions int
	ResultReadGrace       time.Duration
}

var processEnvironmentAllowlist = map[string]struct{}{
	"CODEX_HOME":      {},
	"HOME":            {},
	"LANG":            {},
	"LC_ALL":          {},
	"PATH":            {},
	"SSL_CERT_DIR":    {},
	"SSL_CERT_FILE":   {},
	"TMPDIR":          {},
	"XDG_CONFIG_HOME": {},
}

func DefaultProfiles() map[ExecutionKind]Profile {
	return map[ExecutionKind]Profile{
		ExecutionKindEpisodeNotes: {
			Sandbox: SandboxReadOnly,
		},
		ExecutionKindAssistant: {
			Sandbox:      SandboxReadOnly,
			AllowedTools: []ToolCapability{ToolWebSearch},
		},
		ExecutionKindSmoke: {
			Sandbox: SandboxReadOnly,
		},
	}
}

func NewProcessHost(config ProcessHostConfig) (*ProcessHost, error) {
	normalized, err := normalizeProcessHostConfig(config)
	if err != nil {
		return nil, err
	}
	return &ProcessHost{
		config:     normalized,
		executions: make(map[ExecutionID]*managedExecution),
	}, nil
}

type ProcessHost struct {
	config ProcessHostConfig

	mu         sync.RWMutex
	executions map[ExecutionID]*managedExecution
	closed     bool
}

type ProcessDiagnostics struct {
	TrackedExecutions int `json:"tracked_executions"`
	ActiveExecutions  int `json:"active_executions"`
	LiveProcessGroups int `json:"live_process_groups"`
}

type managedExecution struct {
	mu       sync.Mutex
	snapshot ExecutionSnapshot
	events   []Event
	bytes    int
	notify   chan struct{}

	command     *exec.Cmd
	stdin       *os.File
	pid         int
	runtimeHome string

	writeMu              sync.Mutex
	cancelSupervisorOnce sync.Once

	lastSequence    uint64
	activities      *executionActivities
	startedClosed   bool
	terminalClosed  bool
	nativeAckClosed bool
	processClosed   bool
	terminalFrame   bool
	cancelRequested bool
	subscribers     int
	pendingReads    int
	retainUntil     time.Time
	handoffPending  bool
	handoffUntil    time.Time

	prepared    chan struct{}
	started     chan struct{}
	terminal    chan struct{}
	nativeAck   chan struct{}
	processDone chan struct{}
	cancelDone  chan struct{}
	cancelErr   error
}

// protocolModelProfile is the resolved catalog configuration carried on the
// wire so the host never has to guess model parameters from a kind alone.
type protocolModelProfile struct {
	ProfileID   ModelProfileID `json:"profile_id"`
	Model       string         `json:"model"`
	Effort      string         `json:"effort"`
	ServiceTier string         `json:"service_tier"`
}

type executeFrame struct {
	ProtocolVersion  int                   `json:"protocol_version"`
	Type             string                `json:"type"`
	ExecutionID      ExecutionID           `json:"execution_id"`
	Kind             ExecutionKind         `json:"kind"`
	WorkingDirectory string                `json:"working_directory"`
	Prompt           string                `json:"prompt"`
	OutputSchema     json.RawMessage       `json:"output_schema,omitempty"`
	Sandbox          SandboxMode           `json:"sandbox"`
	AllowedTools     []ToolCapability      `json:"allowed_tools"`
	ModelProfile     *protocolModelProfile `json:"model_profile,omitempty"`
}

type cancelFrame struct {
	ProtocolVersion int         `json:"protocol_version"`
	Type            string      `json:"type"`
	ExecutionID     ExecutionID `json:"execution_id"`
}

type runtimeFrame struct {
	ProtocolVersion    int                `json:"protocol_version"`
	ExecutionID        ExecutionID        `json:"execution_id"`
	Sequence           uint64             `json:"sequence"`
	Type               string             `json:"type"`
	Text               string             `json:"text,omitempty"`
	RuntimeVersion     string             `json:"runtime_version,omitempty"`
	Status             ExecutionStatus    `json:"status,omitempty"`
	Result             json.RawMessage    `json:"result,omitempty"`
	ErrorCode          string             `json:"error_code,omitempty"`
	SafeMessage        string             `json:"safe_message,omitempty"`
	CancellationMethod CancellationMethod `json:"cancellation_method,omitempty"`
	Progress           *Progress          `json:"progress,omitempty"`
}

// progressBounds are the protocol limits for one structured activity frame.
// The host enforces them when producing progress; the module enforces them
// again at the trust boundary so an oversized or malformed payload is a
// protocol failure instead of a silent truncation.
const (
	maxActivityIDBytes    = 128
	maxProgressTextRunes  = 200
	maxProgressMetadata   = 8
	maxMetadataKeyRunes   = 64
	maxMetadataValueRunes = 200
)

// executionActivities tracks per-activity lifecycle state for one execution
// so conflicting, reordered, or post-terminal activity frames fail closed.
type executionActivities struct {
	states   map[string]ProgressState
	ordinals map[string]uint64
	maxSeen  uint64
}

func newExecutionActivities() *executionActivities {
	return &executionActivities{
		states:   make(map[string]ProgressState),
		ordinals: make(map[string]uint64),
	}
}

// accept validates one progress payload against the protocol contract and
// the execution's activity history.
func (a *executionActivities) accept(progress *Progress) bool {
	if progress == nil ||
		progress.ActivityID == "" ||
		len(progress.ActivityID) > maxActivityIDBytes ||
		progress.Ordinal < 1 ||
		progress.ElapsedMS < 0 ||
		len([]rune(progress.DisplayText)) > maxProgressTextRunes ||
		len(progress.Metadata) > maxProgressMetadata {
		return false
	}
	for key, value := range progress.Metadata {
		if key == "" ||
			len([]rune(key)) > maxMetadataKeyRunes ||
			len([]rune(value)) > maxMetadataValueRunes {
			return false
		}
	}
	switch progress.Category {
	case CategoryWebSearch, CategoryReasoning, CategoryPlan,
		CategoryAgentMsg, CategoryTurn, CategoryGenericItem,
		CategoryConnection:
	default:
		return false
	}
	switch progress.State {
	case ProgressStarted:
		if _, exists := a.states[progress.ActivityID]; exists {
			return false
		}
		// Started activities claim the next continuous ordinal; updates and
		// completions must carry the ordinal recorded at start.
		if progress.Ordinal != a.maxSeen+1 {
			return false
		}
		a.maxSeen = progress.Ordinal
		a.states[progress.ActivityID] = ProgressStarted
		a.ordinals[progress.ActivityID] = progress.Ordinal
	case ProgressUpdated:
		if a.states[progress.ActivityID] != ProgressStarted {
			return false
		}
		if a.ordinals[progress.ActivityID] != progress.Ordinal {
			return false
		}
	case ProgressCompleted, ProgressFailed:
		if a.states[progress.ActivityID] != ProgressStarted {
			return false
		}
		if a.ordinals[progress.ActivityID] != progress.Ordinal {
			return false
		}
		a.states[progress.ActivityID] = progress.State
	default:
		return false
	}
	return true
}

func progressEventBytes(progress *Progress) int {
	if progress == nil {
		return 0
	}
	size := len(progress.ActivityID) + len(progress.DisplayText) + 96
	for key, value := range progress.Metadata {
		size += len(key) + len(value) + 8
	}
	return size
}

func (h *ProcessHost) CreateExecution(
	ctx context.Context,
	request ExecutionRequest,
) (ExecutionSnapshot, error) {
	return h.createExecution(ctx, request, nil)
}

func (h *ProcessHost) createExecution(ctx context.Context, request ExecutionRequest, input <-chan ExecutionRequest) (ExecutionSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return ExecutionSnapshot{}, err
	}
	profile, workingDirectory, err := h.validateExecutionRequest(request, input != nil)
	if err != nil {
		return ExecutionSnapshot{}, err
	}
	if err := h.preflightCapabilities(request.RequiredCapabilities); err != nil {
		return ExecutionSnapshot{}, err
	}
	modelProfile, err := resolveProtocolProfile(request.ModelProfile, request.Selection)
	if err != nil {
		return ExecutionSnapshot{}, err
	}

	executionID, err := newExecutionID()
	if err != nil {
		return ExecutionSnapshot{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime execution identity could not be created",
			true,
		)
	}
	frame := executeFrame{
		ProtocolVersion:  ProtocolVersion,
		Type:             "execute",
		ExecutionID:      executionID,
		Kind:             request.Kind,
		WorkingDirectory: workingDirectory,
		Prompt:           request.Prompt,
		OutputSchema:     cloneRawMessage(request.OutputSchema),
		Sandbox:          profile.Sandbox,
		AllowedTools:     append([]ToolCapability{}, profile.AllowedTools...),
		ModelProfile:     modelProfile,
	}
	if input != nil {
		if profile.Sandbox != SandboxReadOnly || len(profile.AllowedTools) > 0 || modelProfile == nil {
			return ExecutionSnapshot{}, newRuntimeError(ErrorCapabilityDenied, "assistant preparation requires a restricted profile", false)
		}
		frame.Type = "prepare"
	}
	encodedFrame, err := json.Marshal(frame)
	if err != nil || len(encodedFrame)+1 > h.config.MaxFrameBytes {
		return ExecutionSnapshot{}, newRuntimeError(
			ErrorInvalidRequest,
			"runtime execution frame exceeds the allowed size",
			false,
		)
	}

	runtimeHome, err := h.createRuntimeHome()
	if err != nil {
		return ExecutionSnapshot{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime isolation directory could not be created",
			true,
		)
	}
	cleanupRuntimeHome := true
	defer func() {
		if cleanupRuntimeHome {
			_ = os.RemoveAll(runtimeHome)
		}
	}()

	stdinReader, stdinWriter, err := os.Pipe()
	if err != nil {
		return ExecutionSnapshot{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime host input could not be created",
			true,
		)
	}
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		_ = stdinReader.Close()
		_ = stdinWriter.Close()
		return ExecutionSnapshot{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime host output could not be created",
			true,
		)
	}
	stderrReader, stderrWriter, err := os.Pipe()
	if err != nil {
		_ = stdinReader.Close()
		_ = stdinWriter.Close()
		_ = stdoutReader.Close()
		_ = stdoutWriter.Close()
		return ExecutionSnapshot{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime host diagnostics could not be created",
			true,
		)
	}

	command := exec.Command(h.config.Command[0], h.config.Command[1:]...)
	command.Dir = workingDirectory
	command.Env = append(
		h.commandEnvironment(),
		runtimeHomeEnvironment+"="+runtimeHome,
	)
	command.Stdin = stdinReader
	command.Stdout = stdoutWriter
	command.Stderr = stderrWriter
	configureProcessGroup(command)

	now := time.Now().UTC()
	execution := &managedExecution{
		snapshot: ExecutionSnapshot{
			ID:        executionID,
			Kind:      request.Kind,
			Status:    StatusStarting,
			CreatedAt: now,
		},
		activities:  newExecutionActivities(),
		notify:      make(chan struct{}),
		command:     command,
		stdin:       stdinWriter,
		runtimeHome: runtimeHome,
		started:     make(chan struct{}),
		terminal:    make(chan struct{}),
		nativeAck:   make(chan struct{}),
		processDone: make(chan struct{}),
		cancelDone:  make(chan struct{}),
	}

	if input != nil {
		execution.prepared = make(chan struct{})
	}

	if err := command.Start(); err != nil {
		closeProcessFiles(
			stdinReader,
			stdinWriter,
			stdoutReader,
			stdoutWriter,
			stderrReader,
			stderrWriter,
		)
		return ExecutionSnapshot{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime host could not start",
			true,
		)
	}
	execution.pid = command.Process.Pid
	_ = stdinReader.Close()
	_ = stdoutWriter.Close()
	_ = stderrWriter.Close()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = signalProcessGroup(execution.pid, syscall.SIGKILL)
		_ = command.Wait()
		_ = stdinWriter.Close()
		_ = stdoutReader.Close()
		_ = stderrReader.Close()
		return ExecutionSnapshot{}, newRuntimeError(
			ErrorHostClosed,
			"runtime host is closed",
			false,
		)
	}
	h.executions[executionID] = execution
	h.mu.Unlock()
	cleanupRuntimeHome = false

	readerDone := make(chan struct{})
	go h.readFrames(execution, stdoutReader, readerDone)
	go func() {
		_, _ = io.Copy(io.Discard, stderrReader)
		_ = stderrReader.Close()
	}()
	go h.waitForProcess(execution, readerDone)

	timer := time.NewTimer(h.config.StartupTimeout)
	defer timer.Stop()
	// Preflight and execution each have a bounded startup. Only the gap
	// after verified preflight and before the caller supplies a prompt
	// belongs to retrieval, which is governed by the request context.
	write := func(command executeFrame) <-chan error {
		result := make(chan error, 1)
		go func() { result <- h.writeFrame(execution, command) }()
		return result
	}
	writeResult := write(frame)
	var prepared, terminal <-chan struct{}
	var activate <-chan ExecutionRequest
	if input != nil {
		terminal = execution.terminal
	}
writing:
	for {
		select {
		case err := <-writeResult:
			if err != nil {
				h.failExecution(execution, ErrorRuntimeUnavailable, "runtime host could not accept the execution")
				h.forceStop(execution, syscall.SIGKILL)
				return ExecutionSnapshot{}, h.snapshotError(execution)
			}
			if input == nil {
				break writing
			}
			prepared = execution.prepared
		case <-prepared:
			timer.Stop()
			prepared = nil
			activate = input
		case req := <-activate:
			timer.Reset(h.config.StartupTimeout)
			input, activate, terminal = nil, nil, nil
			frame.Type, frame.Prompt, frame.OutputSchema = "execute", req.Prompt, req.OutputSchema
			writeResult = write(frame)
		case <-terminal:
			return ExecutionSnapshot{}, h.snapshotError(execution)
		case <-ctx.Done():
			execution.mu.Lock()
			execution.cancelRequested = true
			execution.mu.Unlock()
			h.stopForCancellation(
				execution,
				syscall.SIGKILL,
				CancellationSIGKILL,
			)
			return ExecutionSnapshot{}, ctx.Err()
		case <-timer.C:
			h.failExecution(
				execution,
				ErrorRuntimeUnavailable,
				"runtime host preflight timed out",
			)
			h.forceStop(execution, syscall.SIGKILL)
			return ExecutionSnapshot{}, h.snapshotError(execution)
		}
	}

	return h.waitForStart(ctx, execution, timer.C)
}

func (h *ProcessHost) waitForStart(
	ctx context.Context,
	execution *managedExecution,
	timeout <-chan time.Time,
) (ExecutionSnapshot, error) {
	select {
	case <-execution.started:
		return h.snapshot(execution), nil
	case <-execution.terminal:
		// A fast turn may have already ended before the caller resumes.
		// Once started, hand off its ID so subscribers can read the outcome.
		select {
		case <-execution.started:
			return h.snapshot(execution), nil
		default:
			return ExecutionSnapshot{}, h.snapshotError(execution)
		}
	case <-ctx.Done():
		cancelCtx, cancel := context.WithTimeout(
			context.Background(),
			h.config.NativeCancelTimeout+h.config.TerminateTimeout+h.config.KillTimeout,
		)
		_, _ = h.CancelExecution(cancelCtx, h.snapshot(execution).ID)
		cancel()
		return ExecutionSnapshot{}, ctx.Err()
	case <-timeout:
		h.failExecution(
			execution,
			ErrorRuntimeUnavailable,
			"runtime host preflight timed out",
		)
		h.forceStop(execution, syscall.SIGKILL)
		return ExecutionSnapshot{}, h.snapshotError(execution)
	}
}

func (h *ProcessHost) SubscribeExecution(
	ctx context.Context,
	executionID ExecutionID,
) (<-chan Event, error) {
	execution, err := h.acquireSubscriber(executionID)
	if err != nil {
		return nil, err
	}
	output := make(chan Event, h.config.SubscriberBufferSize)
	go func() {
		defer close(output)
		expectsResultRead := false
		defer func() {
			h.releaseSubscriber(execution, expectsResultRead)
		}()
		index := 0
		for {
			execution.mu.Lock()
			pending := append([]Event(nil), execution.events[index:]...)
			index = len(execution.events)
			terminal := execution.snapshot.Status.Terminal()
			processClosed := execution.processClosed
			notify := execution.notify
			execution.mu.Unlock()

			for _, event := range pending {
				select {
				case output <- event:
				case <-ctx.Done():
					return
				}
			}
			if terminal && processClosed {
				expectsResultRead = true
				return
			}
			select {
			case <-notify:
			case <-execution.processDone:
			case <-ctx.Done():
				return
			}
		}
	}()
	return output, nil
}

func (h *ProcessHost) CancelExecution(
	ctx context.Context,
	executionID ExecutionID,
) (CancellationResult, error) {
	execution, err := h.execution(executionID)
	if err != nil {
		return CancellationResult{}, err
	}

	execution.mu.Lock()
	if execution.snapshot.Status.Terminal() {
		status := execution.snapshot.Status
		method := execution.snapshot.CancellationMethod
		if method == CancellationNone {
			method = CancellationAlreadyTerminal
		}
		execution.mu.Unlock()
		return CancellationResult{
			ExecutionID: executionID,
			Status:      status,
			Method:      method,
		}, nil
	}
	firstRequest := !execution.cancelRequested
	execution.cancelRequested = true
	execution.mu.Unlock()

	if firstRequest {
		if err := h.writeFrame(execution, cancelFrame{
			ProtocolVersion: ProtocolVersion,
			Type:            "cancel",
			ExecutionID:     executionID,
		}); err != nil {
			h.stopForCancellation(
				execution,
				syscall.SIGTERM,
				CancellationSIGTERM,
			)
		}
	}

	execution.cancelSupervisorOnce.Do(func() {
		go h.superviseCancellation(execution)
	})
	select {
	case <-execution.processDone:
		return h.cancellationResult(execution), nil
	case <-execution.cancelDone:
		execution.mu.Lock()
		cancelErr := execution.cancelErr
		execution.mu.Unlock()
		if cancelErr != nil {
			return CancellationResult{}, cancelErr
		}
		return h.cancellationResult(execution), nil
	case <-ctx.Done():
		return CancellationResult{}, ctx.Err()
	}
}

func (h *ProcessHost) superviseCancellation(execution *managedExecution) {
	defer close(execution.cancelDone)
	nativeTimer := time.NewTimer(h.config.NativeCancelTimeout)
	defer nativeTimer.Stop()
	sentSIGTERM := false
	select {
	case <-execution.nativeAck:
		h.setCancellationMethod(execution, CancellationNativeInterrupt)
	case <-execution.processDone:
		return
	case <-nativeTimer.C:
		sentSIGTERM = h.stopForCancellation(
			execution,
			syscall.SIGTERM,
			CancellationSIGTERM,
		)
	}

	if h.waitForDone(
		context.Background(),
		execution.processDone,
		h.config.TerminateTimeout,
	) {
		return
	}
	if !sentSIGTERM {
		h.stopForCancellation(
			execution,
			syscall.SIGTERM,
			CancellationSIGTERM,
		)
		if h.waitForDone(
			context.Background(),
			execution.processDone,
			h.config.TerminateTimeout,
		) {
			return
		}
	}
	h.stopForCancellation(
		execution,
		syscall.SIGKILL,
		CancellationSIGKILL,
	)
	if !h.waitForDone(
		context.Background(),
		execution.processDone,
		h.config.KillTimeout,
	) {
		execution.mu.Lock()
		execution.cancelErr = newRuntimeError(
			ErrorExecutionFailed,
			"runtime process could not be reaped",
			true,
		)
		execution.mu.Unlock()
	}
}

func (h *ProcessHost) GetExecution(
	ctx context.Context,
	executionID ExecutionID,
) (ExecutionSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return ExecutionSnapshot{}, err
	}
	execution, err := h.execution(executionID)
	if err != nil {
		return ExecutionSnapshot{}, err
	}
	snapshot := h.snapshotAndMarkRead(execution)
	h.evictTerminalExecutions()
	return snapshot, nil
}

func (h *ProcessHost) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	executions := make([]*managedExecution, 0, len(h.executions))
	for _, execution := range h.executions {
		executions = append(executions, execution)
	}
	h.mu.Unlock()

	var closeErrors []error
	for _, execution := range executions {
		execution.mu.Lock()
		terminal := execution.snapshot.Status.Terminal()
		executionID := execution.snapshot.ID
		execution.mu.Unlock()
		if !terminal {
			if _, err := h.CancelExecution(ctx, executionID); err != nil {
				closeErrors = append(closeErrors, err)
				h.forceStopForClose(execution)
			}
		}
		select {
		case <-execution.processDone:
		case <-ctx.Done():
			for _, pending := range executions {
				h.forceStopForClose(pending)
			}
			closeErrors = append(closeErrors, ctx.Err())
			return errors.Join(closeErrors...)
		}
	}
	return errors.Join(closeErrors...)
}

func (h *ProcessHost) Diagnostics() ProcessDiagnostics {
	h.mu.RLock()
	executions := make([]*managedExecution, 0, len(h.executions))
	for _, execution := range h.executions {
		executions = append(executions, execution)
	}
	h.mu.RUnlock()

	diagnostics := ProcessDiagnostics{TrackedExecutions: len(executions)}
	for _, execution := range executions {
		execution.mu.Lock()
		processClosed := execution.processClosed
		pid := execution.pid
		execution.mu.Unlock()
		if !processClosed {
			diagnostics.ActiveExecutions++
		}
		if processGroupAlive(pid) {
			diagnostics.LiveProcessGroups++
		}
	}
	return diagnostics
}

// resolveProtocolProfile resolves a requested profile ID against the single
// catalog. An empty ID keeps the runtime default configuration; an unknown ID
// is rejected instead of being substituted with any other profile.
func resolveProtocolProfile(id ModelProfileID, selected *Selection) (*protocolModelProfile, error) {
	if id == "" && selected == nil {
		return nil, nil
	}
	profile, exists := ResolveModelProfile(id)
	if selected != nil {
		if id != "" && id != selected.ID {
			return nil, newRuntimeError(ErrorInvalidRequest, "conflicting profile", false)
		}
		profile, exists = selected.Resolve()
		id = selected.ID
	}
	if !exists {
		return nil, newRuntimeError(
			ErrorInvalidRequest,
			"runtime model profile is not allowed",
			false,
		)
	}
	return &protocolModelProfile{
		ProfileID:   id,
		Model:       profile.Model,
		Effort:      profile.Effort,
		ServiceTier: profile.ServiceTier,
	}, nil
}

func (h *ProcessHost) validateExecutionRequest(
	request ExecutionRequest, preparing bool,
) (Profile, string, error) {
	h.mu.RLock()
	closed := h.closed
	h.mu.RUnlock()
	if closed {
		return Profile{}, "", newRuntimeError(
			ErrorHostClosed,
			"runtime host is closed",
			false,
		)
	}
	profile, exists := h.config.Profiles[request.Kind]
	if !exists {
		return Profile{}, "", newRuntimeError(
			ErrorInvalidRequest,
			"runtime execution kind is not allowed",
			false,
		)
	}
	if (!preparing && strings.TrimSpace(request.Prompt) == "") ||
		len(request.Prompt) > h.config.MaxPromptBytes {
		return Profile{}, "", newRuntimeError(
			ErrorInvalidRequest,
			"runtime prompt is missing or exceeds the allowed size",
			false,
		)
	}
	if len(request.OutputSchema) > h.config.MaxSchemaBytes ||
		(len(request.OutputSchema) > 0 && !jsonObject(request.OutputSchema)) {
		return Profile{}, "", newRuntimeError(
			ErrorInvalidRequest,
			"runtime output schema is invalid",
			false,
		)
	}
	if request.Kind != ExecutionKindAssistant && len(request.OutputSchema) == 0 {
		return Profile{}, "", newRuntimeError(
			ErrorInvalidRequest,
			"runtime output schema is required for this execution kind",
			false,
		)
	}
	if request.ToolRestriction != nil {
		profileTools := make(
			map[ToolCapability]struct{},
			len(profile.AllowedTools),
		)
		for _, tool := range profile.AllowedTools {
			profileTools[tool] = struct{}{}
		}
		seen := make(
			map[ToolCapability]struct{},
			len(request.ToolRestriction.Allowed),
		)
		restricted := make(
			[]ToolCapability,
			0,
			len(request.ToolRestriction.Allowed),
		)
		for _, tool := range request.ToolRestriction.Allowed {
			if _, allowed := profileTools[tool]; !allowed {
				return Profile{}, "", newRuntimeError(
					ErrorInvalidRequest,
					"runtime execution cannot broaden its tool profile",
					false,
				)
			}
			if _, duplicate := seen[tool]; duplicate {
				return Profile{}, "", newRuntimeError(
					ErrorInvalidRequest,
					"runtime execution tool restriction contains a duplicate capability",
					false,
				)
			}
			seen[tool] = struct{}{}
			restricted = append(restricted, tool)
		}
		profile.AllowedTools = restricted
	}
	workingDirectory, err := h.resolveWorkingDirectory(request.WorkingDirectory)
	if err != nil {
		return Profile{}, "", err
	}
	return profile, workingDirectory, nil
}

func (h *ProcessHost) resolveWorkingDirectory(value string) (string, error) {
	if !filepath.IsAbs(value) {
		return "", newRuntimeError(
			ErrorInvalidRequest,
			"runtime working directory must be absolute",
			false,
		)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(value))
	if err != nil {
		return "", newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime working directory is unavailable",
			false,
		)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime working directory is unavailable",
			false,
		)
	}
	relative, err := filepath.Rel(h.config.WorkRoot, resolved)
	if err != nil ||
		relative == "." ||
		relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", newRuntimeError(
			ErrorInvalidRequest,
			"runtime working directory is outside the managed root",
			false,
		)
	}
	return resolved, nil
}

func (h *ProcessHost) preflightCapabilities(required []string) error {
	seen := make(map[string]struct{}, len(required))
	for _, name := range required {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(name) != name {
			return newRuntimeError(
				ErrorInvalidRequest,
				"runtime capability name is invalid",
				false,
			)
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		candidate, allowed := h.config.Capabilities[name]
		if !allowed {
			return newRuntimeError(
				ErrorRuntimeUnavailable,
				"required runtime capability is not configured",
				false,
			)
		}
		if filepath.IsAbs(candidate) {
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() {
				return newRuntimeError(
					ErrorRuntimeUnavailable,
					"required runtime capability is unavailable",
					false,
				)
			}
			continue
		}
		if _, err := exec.LookPath(candidate); err != nil {
			return newRuntimeError(
				ErrorRuntimeUnavailable,
				"required runtime capability is unavailable",
				false,
			)
		}
	}
	return nil
}

func (h *ProcessHost) readFrames(
	execution *managedExecution,
	reader *os.File,
	done chan<- struct{},
) {
	defer close(done)
	defer reader.Close()
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), h.config.MaxFrameBytes)
	for scanner.Scan() {
		frame, err := decodeRuntimeFrame(scanner.Bytes())
		if err != nil {
			h.failExecution(
				execution,
				ErrorProtocol,
				"runtime host emitted an invalid protocol frame",
			)
			h.forceStop(execution, syscall.SIGKILL)
			return
		}
		if !h.acceptFrame(execution, frame) {
			h.forceStop(execution, syscall.SIGKILL)
			return
		}
	}
	if scanner.Err() != nil {
		h.failExecution(
			execution,
			ErrorProtocol,
			"runtime host event stream exceeded protocol limits",
		)
		h.forceStop(execution, syscall.SIGKILL)
	}
}

func (h *ProcessHost) acceptFrame(
	execution *managedExecution,
	frame runtimeFrame,
) bool {
	execution.mu.Lock()
	defer execution.mu.Unlock()

	if frame.ProtocolVersion != ProtocolVersion ||
		frame.ExecutionID == "" ||
		frame.ExecutionID != execution.snapshot.ID ||
		frame.Sequence != execution.lastSequence+1 ||
		execution.terminalFrame {
		h.failExecutionLocked(
			execution,
			ErrorProtocol,
			"runtime event identity or ordering is invalid",
		)
		return false
	}
	execution.lastSequence = frame.Sequence
	now := time.Now().UTC()

	switch frame.Type {
	case "prepared":
		if execution.prepared == nil || frame.Sequence != 1 || execution.snapshot.Status != StatusStarting {
			h.failExecutionLocked(execution, ErrorProtocol, "runtime preparation frame is invalid")
			return false
		}
		close(execution.prepared)
	case "ready":
		if execution.snapshot.Status != StatusStarting ||
			strings.TrimSpace(frame.RuntimeVersion) == "" {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime readiness frame is invalid",
			)
			return false
		}
		execution.snapshot.Status = StatusRunning
		execution.snapshot.RuntimeVersion = frame.RuntimeVersion
		execution.snapshot.StartedAt = &now
		execution.handoffPending = true
		execution.handoffUntil = now.Add(h.config.ResultReadGrace)
		time.AfterFunc(h.config.ResultReadGrace, h.evictTerminalExecutions)
		if !h.appendEventLocked(execution, Event{
			ExecutionID: execution.snapshot.ID,
			Sequence:    frame.Sequence,
			Type:        EventStarted,
			ObservedAt:  now,
		}) {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime event stream exceeded configured limits",
			)
			return false
		}
		if !execution.startedClosed {
			close(execution.started)
			execution.startedClosed = true
		}
	case "output_delta":
		if execution.snapshot.Status != StatusRunning || frame.Text == "" {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime output event is invalid",
			)
			return false
		}
		if !h.appendEventLocked(execution, Event{
			ExecutionID: execution.snapshot.ID,
			Sequence:    frame.Sequence,
			Type:        EventOutputDelta,
			Text:        frame.Text,
			ObservedAt:  now,
		}) {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime event stream exceeded configured limits",
			)
			return false
		}
	case "progress":
		if execution.snapshot.Status != StatusRunning ||
			frame.Text != "" ||
			!execution.activities.accept(frame.Progress) {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime progress event is invalid",
			)
			return false
		}
		if !h.appendEventLocked(execution, Event{
			ExecutionID: execution.snapshot.ID,
			Sequence:    frame.Sequence,
			Type:        EventProgress,
			Progress:    frame.Progress,
			ObservedAt:  now,
		}) {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime event stream exceeded configured limits",
			)
			return false
		}
	case "cancel_ack":
		if !execution.cancelRequested ||
			frame.CancellationMethod != CancellationNativeInterrupt {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime cancellation acknowledgement is invalid",
			)
			return false
		}
		if execution.snapshot.CancellationMethod == CancellationNone {
			execution.snapshot.CancellationMethod = CancellationNativeInterrupt
		}
		if !h.appendEventLocked(execution, Event{
			ExecutionID: execution.snapshot.ID,
			Sequence:    frame.Sequence,
			Type:        EventCancellationRequest,
			ObservedAt:  now,
		}) {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime event stream exceeded configured limits",
			)
			return false
		}
		if !execution.nativeAckClosed {
			close(execution.nativeAck)
			execution.nativeAckClosed = true
		}
	case "terminal":
		if !h.acceptTerminalLocked(execution, frame, now) {
			return false
		}
	default:
		h.failExecutionLocked(
			execution,
			ErrorProtocol,
			"runtime event type is not supported",
		)
		return false
	}
	return true
}

func (h *ProcessHost) acceptTerminalLocked(
	execution *managedExecution,
	frame runtimeFrame,
	now time.Time,
) bool {
	switch frame.Status {
	case StatusCompleted:
		if execution.snapshot.Status != StatusRunning ||
			len(frame.Result) == 0 ||
			len(frame.Result) > h.config.MaxResultBytes ||
			!jsonObject(frame.Result) {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime completed with an invalid structured result",
			)
			return false
		}
		execution.snapshot.Result = cloneRawMessage(frame.Result)
	case StatusFailed:
		if strings.TrimSpace(frame.ErrorCode) == "" ||
			strings.TrimSpace(frame.SafeMessage) == "" {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime failed without a safe error",
			)
			return false
		}
		execution.snapshot.ErrorCode = frame.ErrorCode
		execution.snapshot.SafeMessage = frame.SafeMessage
	case StatusCancelled:
		if !execution.cancelRequested {
			h.failExecutionLocked(
				execution,
				ErrorProtocol,
				"runtime cancelled without a matching request",
			)
			return false
		}
	default:
		h.failExecutionLocked(
			execution,
			ErrorProtocol,
			"runtime terminal status is invalid",
		)
		return false
	}

	execution.snapshot.Status = frame.Status
	execution.snapshot.CompletedAt = &now
	execution.terminalFrame = true
	if !h.appendEventLocked(execution, Event{
		ExecutionID: execution.snapshot.ID,
		Sequence:    frame.Sequence,
		Type:        EventTerminal,
		ObservedAt:  now,
	}) {
		h.failExecutionLocked(
			execution,
			ErrorProtocol,
			"runtime event stream exceeded configured limits",
		)
		return false
	}
	if !execution.terminalClosed {
		close(execution.terminal)
		execution.terminalClosed = true
	}
	go h.ensureTerminalProcessExit(execution)
	return true
}

func (h *ProcessHost) appendEventLocked(
	execution *managedExecution,
	event Event,
) bool {
	eventBytes := len(event.Text) + progressEventBytes(event.Progress) + 64
	if len(execution.events)+1 > h.config.MaxEvents ||
		execution.bytes+eventBytes > h.config.MaxEventBytes {
		return false
	}
	execution.events = append(execution.events, event)
	execution.bytes += eventBytes
	close(execution.notify)
	execution.notify = make(chan struct{})
	return true
}

func (h *ProcessHost) failExecution(
	execution *managedExecution,
	code string,
	message string,
) {
	execution.mu.Lock()
	h.failExecutionLocked(execution, code, message)
	execution.mu.Unlock()
}

func (h *ProcessHost) failExecutionLocked(
	execution *managedExecution,
	code string,
	message string,
) {
	now := time.Now().UTC()
	execution.lastSequence++
	execution.snapshot.Status = StatusFailed
	execution.snapshot.Result = nil
	execution.snapshot.ErrorCode = code
	execution.snapshot.SafeMessage = message
	execution.snapshot.CompletedAt = &now
	execution.terminalFrame = true
	event := Event{
		ExecutionID: execution.snapshot.ID,
		Sequence:    execution.lastSequence,
		Type:        EventTerminal,
		ObservedAt:  now,
	}
	execution.events = append(execution.events, event)
	execution.bytes += 64
	close(execution.notify)
	execution.notify = make(chan struct{})
	if !execution.terminalClosed {
		close(execution.terminal)
		execution.terminalClosed = true
	}
}

func (h *ProcessHost) waitForProcess(
	execution *managedExecution,
	readerDone <-chan struct{},
) {
	waitErr := execution.command.Wait()
	cleanupSignal := h.ensureProcessGroupStopped(execution.pid)
	_ = execution.stdin.Close()
	<-readerDone
	_ = os.RemoveAll(execution.runtimeHome)

	execution.mu.Lock()
	if cleanupSignal != CancellationNone &&
		execution.snapshot.Status == StatusCompleted {
		h.failExecutionLocked(
			execution,
			ErrorProtocol,
			"runtime child process required orphan cleanup",
		)
	}
	if !execution.snapshot.Status.Terminal() {
		now := time.Now().UTC()
		execution.lastSequence++
		cancellationMethod := execution.snapshot.CancellationMethod
		if cancellationMethod == CancellationNone {
			cancellationMethod = cleanupSignal
		}
		if execution.cancelRequested &&
			cancellationMethod != CancellationNone {
			execution.snapshot.Status = StatusCancelled
			execution.snapshot.CancellationMethod = cancellationMethod
		} else {
			execution.snapshot.Status = StatusFailed
			execution.snapshot.ErrorCode = ErrorProtocol
			execution.snapshot.SafeMessage = "runtime host exited without a terminal result"
		}
		execution.snapshot.CompletedAt = &now
		execution.events = append(execution.events, Event{
			ExecutionID: execution.snapshot.ID,
			Sequence:    execution.lastSequence,
			Type:        EventTerminal,
			ObservedAt:  now,
		})
		close(execution.notify)
		execution.notify = make(chan struct{})
		if !execution.terminalClosed {
			close(execution.terminal)
			execution.terminalClosed = true
		}
	} else if waitErr != nil &&
		execution.snapshot.Status == StatusCompleted {
		h.failExecutionLocked(
			execution,
			ErrorProtocol,
			"runtime host exited abnormally after completion",
		)
	}
	execution.processClosed = true
	close(execution.processDone)
	execution.mu.Unlock()
	h.evictTerminalExecutions()
}

func (h *ProcessHost) ensureProcessGroupStopped(pid int) CancellationMethod {
	deadline := time.Now().Add(h.config.PostExitGrace)
	for processGroupAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !processGroupAlive(pid) {
		return CancellationNone
	}
	sentSIGTERM := signalLiveProcessGroup(pid, syscall.SIGTERM)
	deadline = time.Now().Add(h.config.TerminateTimeout)
	for processGroupAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !processGroupAlive(pid) {
		if sentSIGTERM {
			return CancellationSIGTERM
		}
		return CancellationNone
	}
	sentSIGKILL := signalLiveProcessGroup(pid, syscall.SIGKILL)
	deadline = time.Now().Add(h.config.KillTimeout)
	for processGroupAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sentSIGKILL {
		return CancellationSIGKILL
	}
	return CancellationNone
}

func (h *ProcessHost) forceStop(
	execution *managedExecution,
	signal syscall.Signal,
) {
	_ = signalProcessGroup(execution.pid, signal)
}

func (h *ProcessHost) forceStopForClose(execution *managedExecution) {
	execution.mu.Lock()
	if execution.processClosed {
		execution.mu.Unlock()
		return
	}
	execution.cancelRequested = true
	execution.mu.Unlock()
	h.stopForCancellation(
		execution,
		syscall.SIGKILL,
		CancellationSIGKILL,
	)
}

func (h *ProcessHost) ensureTerminalProcessExit(execution *managedExecution) {
	if h.waitForDone(
		context.Background(),
		execution.processDone,
		h.config.TerminateTimeout,
	) {
		return
	}
	h.forceStop(execution, syscall.SIGTERM)
	if h.waitForDone(
		context.Background(),
		execution.processDone,
		h.config.TerminateTimeout,
	) {
		return
	}
	h.forceStop(execution, syscall.SIGKILL)
}

func (h *ProcessHost) setCancellationMethod(
	execution *managedExecution,
	method CancellationMethod,
) {
	execution.mu.Lock()
	h.setCancellationMethodLocked(execution, method)
	execution.mu.Unlock()
}

func (h *ProcessHost) stopForCancellation(
	execution *managedExecution,
	signal syscall.Signal,
	method CancellationMethod,
) bool {
	execution.mu.Lock()
	defer execution.mu.Unlock()
	if execution.processClosed ||
		!signalLiveProcessGroup(execution.pid, signal) {
		return false
	}
	h.setCancellationMethodLocked(execution, method)
	return true
}

func (h *ProcessHost) setCancellationMethodLocked(
	execution *managedExecution,
	method CancellationMethod,
) {
	switch {
	case method == CancellationSIGKILL:
		execution.snapshot.CancellationMethod = method
	case method == CancellationSIGTERM &&
		execution.snapshot.CancellationMethod != CancellationSIGKILL:
		execution.snapshot.CancellationMethod = method
	case execution.snapshot.CancellationMethod == CancellationNone:
		execution.snapshot.CancellationMethod = method
	}
}

func (h *ProcessHost) waitForDone(
	ctx context.Context,
	done <-chan struct{},
	timeout time.Duration,
) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

func (h *ProcessHost) cancellationResult(
	execution *managedExecution,
) CancellationResult {
	execution.mu.Lock()
	defer execution.mu.Unlock()
	return CancellationResult{
		ExecutionID: execution.snapshot.ID,
		Status:      execution.snapshot.Status,
		Method:      execution.snapshot.CancellationMethod,
	}
}

func (h *ProcessHost) execution(
	executionID ExecutionID,
) (*managedExecution, error) {
	if executionID == "" {
		return nil, newRuntimeError(
			ErrorExecutionNotFound,
			"runtime execution was not found",
			false,
		)
	}
	h.mu.RLock()
	execution := h.executions[executionID]
	h.mu.RUnlock()
	if execution == nil {
		return nil, newRuntimeError(
			ErrorExecutionNotFound,
			"runtime execution was not found",
			false,
		)
	}
	return execution, nil
}

func (h *ProcessHost) acquireSubscriber(
	executionID ExecutionID,
) (*managedExecution, error) {
	if executionID == "" {
		return nil, newRuntimeError(
			ErrorExecutionNotFound,
			"runtime execution was not found",
			false,
		)
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	execution := h.executions[executionID]
	if execution == nil {
		return nil, newRuntimeError(
			ErrorExecutionNotFound,
			"runtime execution was not found",
			false,
		)
	}
	execution.mu.Lock()
	execution.handoffPending = false
	execution.handoffUntil = time.Time{}
	execution.subscribers++
	execution.mu.Unlock()
	return execution, nil
}

func (h *ProcessHost) releaseSubscriber(
	execution *managedExecution,
	expectsResultRead bool,
) {
	execution.mu.Lock()
	if execution.subscribers > 0 {
		execution.subscribers--
	}
	if expectsResultRead {
		execution.pendingReads++
		execution.retainUntil = time.Now().UTC().Add(h.config.ResultReadGrace)
	}
	execution.mu.Unlock()
	if expectsResultRead {
		time.AfterFunc(h.config.ResultReadGrace, h.evictTerminalExecutions)
	}
	h.evictTerminalExecutions()
}

func (h *ProcessHost) evictTerminalExecutions() {
	type candidate struct {
		id          ExecutionID
		completedAt time.Time
		createdAt   time.Time
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().UTC()
	candidates := make([]candidate, 0, len(h.executions))
	for executionID, execution := range h.executions {
		execution.mu.Lock()
		terminal := execution.snapshot.Status.Terminal()
		processClosed := execution.processClosed
		createdAt := execution.snapshot.CreatedAt
		completedAt := execution.snapshot.CompletedAt
		subscribers := execution.subscribers
		pendingReads := execution.pendingReads
		retainUntil := execution.retainUntil
		handoffPending := execution.handoffPending
		handoffUntil := execution.handoffUntil
		execution.mu.Unlock()
		if !terminal ||
			!processClosed ||
			completedAt == nil ||
			subscribers > 0 ||
			(handoffPending && now.Before(handoffUntil)) ||
			(pendingReads > 0 && now.Before(retainUntil)) {
			continue
		}
		candidates = append(candidates, candidate{
			id:          executionID,
			completedAt: *completedAt,
			createdAt:   createdAt,
		})
	}
	if len(candidates) <= h.config.MaxRetainedExecutions {
		return
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].createdAt.Equal(candidates[j].createdAt) {
			return candidates[i].createdAt.Before(candidates[j].createdAt)
		}
		if !candidates[i].completedAt.Equal(candidates[j].completedAt) {
			return candidates[i].completedAt.Before(candidates[j].completedAt)
		}
		return candidates[i].id < candidates[j].id
	})
	for _, expired := range candidates[:len(candidates)-h.config.MaxRetainedExecutions] {
		delete(h.executions, expired.id)
	}
}

func (h *ProcessHost) snapshot(
	execution *managedExecution,
) ExecutionSnapshot {
	execution.mu.Lock()
	defer execution.mu.Unlock()
	snapshot := execution.snapshot
	snapshot.Result = cloneRawMessage(snapshot.Result)
	return snapshot
}

func (h *ProcessHost) snapshotAndMarkRead(
	execution *managedExecution,
) ExecutionSnapshot {
	execution.mu.Lock()
	defer execution.mu.Unlock()
	snapshot := execution.snapshot
	snapshot.Result = cloneRawMessage(snapshot.Result)
	if snapshot.Status.Terminal() {
		execution.handoffPending = false
		execution.handoffUntil = time.Time{}
		if execution.pendingReads > 0 {
			execution.pendingReads--
		}
		if execution.pendingReads == 0 {
			execution.retainUntil = time.Time{}
		}
	}
	return snapshot
}

func (h *ProcessHost) snapshotError(
	execution *managedExecution,
) error {
	snapshot := h.snapshot(execution)
	code := snapshot.ErrorCode
	if code == "" {
		code = ErrorExecutionFailed
	}
	message := snapshot.SafeMessage
	if message == "" {
		message = "runtime execution failed"
	}
	return newRuntimeError(
		code,
		message,
		code == ErrorRuntimeUnavailable || code == ErrorExecutionFailed,
	)
}

func (h *ProcessHost) writeFrame(
	execution *managedExecution,
	frame any,
) error {
	payload, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if len(payload)+1 > h.config.MaxFrameBytes {
		return fmt.Errorf("runtime command exceeds frame limit")
	}
	execution.writeMu.Lock()
	defer execution.writeMu.Unlock()
	if _, err := execution.stdin.Write(append(payload, '\n')); err != nil {
		return err
	}
	return nil
}

func (h *ProcessHost) commandEnvironment() []string {
	environment := make(map[string]string, len(processEnvironmentAllowlist))
	for name := range processEnvironmentAllowlist {
		if value, exists := os.LookupEnv(name); exists {
			environment[name] = value
		}
	}
	for name, value := range h.config.Environment {
		environment[name] = value
	}
	for name, value := range h.config.testEnvironment {
		environment[name] = value
	}
	if h.config.HTTPSProxy != "" {
		environment[runtimeProxyEnvironment] = h.config.HTTPSProxy
	}
	return environmentMap(environment)
}

func (h *ProcessHost) createRuntimeHome() (string, error) {
	tempRoot := ""
	if value := h.config.Environment["TMPDIR"]; value != "" {
		tempRoot = value
	}
	if value := h.config.testEnvironment["TMPDIR"]; value != "" {
		tempRoot = value
	}
	return os.MkdirTemp(tempRoot, runtimeHomePrefix)
}

func normalizeProcessHostConfig(
	config ProcessHostConfig,
) (ProcessHostConfig, error) {
	config.HTTPSProxy = strings.TrimSpace(config.HTTPSProxy)
	if config.HTTPSProxy != "" {
		proxy, err := url.Parse(config.HTTPSProxy)
		if err != nil || (proxy.Scheme != "http" && proxy.Scheme != "https") ||
			proxy.Hostname() == "" || proxy.User != nil ||
			(proxy.Path != "" && proxy.Path != "/") || proxy.ForceQuery || proxy.RawQuery != "" || proxy.Fragment != "" {
			return ProcessHostConfig{}, newRuntimeError(
				ErrorInvalidRequest,
				"runtime HTTPS proxy must be an HTTP or HTTPS proxy URL without credentials",
				false,
			)
		}
	}
	if len(config.Command) == 0 || strings.TrimSpace(config.Command[0]) == "" {
		return ProcessHostConfig{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime host command is not configured",
			false,
		)
	}
	commandPath, err := exec.LookPath(config.Command[0])
	if err != nil {
		return ProcessHostConfig{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime host command is unavailable",
			false,
		)
	}
	commandPath, err = filepath.Abs(commandPath)
	if err != nil {
		return ProcessHostConfig{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime host command could not be resolved",
			false,
		)
	}
	config.Command = append([]string(nil), config.Command...)
	config.Command[0] = commandPath

	if !filepath.IsAbs(config.WorkRoot) {
		return ProcessHostConfig{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime managed root must be absolute",
			false,
		)
	}
	workRoot, err := filepath.EvalSymlinks(filepath.Clean(config.WorkRoot))
	if err != nil {
		return ProcessHostConfig{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime managed root is unavailable",
			false,
		)
	}
	info, err := os.Stat(workRoot)
	if err != nil || !info.IsDir() {
		return ProcessHostConfig{}, newRuntimeError(
			ErrorRuntimeUnavailable,
			"runtime managed root is unavailable",
			false,
		)
	}
	config.WorkRoot = workRoot

	if len(config.Profiles) == 0 {
		config.Profiles = DefaultProfiles()
	} else {
		config.Profiles = cloneProfiles(config.Profiles)
	}
	for kind, profile := range config.Profiles {
		if strings.TrimSpace(string(kind)) == "" {
			return ProcessHostConfig{}, newRuntimeError(
				ErrorInvalidRequest,
				"runtime profile kind is invalid",
				false,
			)
		}
		switch profile.Sandbox {
		case SandboxReadOnly, SandboxWorkspaceWrite:
		default:
			return ProcessHostConfig{}, newRuntimeError(
				ErrorInvalidRequest,
				"runtime sandbox profile is invalid",
				false,
			)
		}
		seenTools := make(map[ToolCapability]struct{}, len(profile.AllowedTools))
		for _, tool := range profile.AllowedTools {
			if tool != ToolWebSearch {
				return ProcessHostConfig{}, newRuntimeError(
					ErrorInvalidRequest,
					"runtime tool profile contains an unknown capability",
					false,
				)
			}
			if _, exists := seenTools[tool]; exists {
				return ProcessHostConfig{}, newRuntimeError(
					ErrorInvalidRequest,
					"runtime tool profile contains a duplicate capability",
					false,
				)
			}
			seenTools[tool] = struct{}{}
		}
	}
	config.Capabilities = cloneStringMap(config.Capabilities)
	for name, value := range config.Environment {
		if _, allowed := processEnvironmentAllowlist[name]; !allowed ||
			strings.ContainsRune(name, '\x00') ||
			strings.ContainsRune(value, '\x00') {
			return ProcessHostConfig{}, newRuntimeError(
				ErrorInvalidRequest,
				"runtime environment contains a forbidden variable",
				false,
			)
		}
	}
	config.Environment = cloneOptionalStringMap(config.Environment)
	config.testEnvironment = cloneOptionalStringMap(config.testEnvironment)

	if config.StartupTimeout <= 0 {
		config.StartupTimeout = defaultStartupTimeout
	}
	if config.NativeCancelTimeout <= 0 {
		config.NativeCancelTimeout = defaultNativeCancelWait
	}
	if config.TerminateTimeout <= 0 {
		config.TerminateTimeout = defaultTerminateWait
	}
	if config.KillTimeout <= 0 {
		config.KillTimeout = defaultKillWait
	}
	if config.PostExitGrace <= 0 {
		config.PostExitGrace = defaultPostExitGrace
	}
	if config.MaxFrameBytes <= 0 {
		config.MaxFrameBytes = defaultMaxFrameBytes
	}
	if config.MaxEventBytes <= 0 {
		config.MaxEventBytes = defaultMaxEventBytes
	}
	if config.MaxEvents <= 0 {
		config.MaxEvents = defaultMaxEvents
	}
	if config.MaxPromptBytes <= 0 {
		config.MaxPromptBytes = defaultMaxPromptBytes
	}
	if config.MaxSchemaBytes <= 0 {
		config.MaxSchemaBytes = defaultMaxSchemaBytes
	}
	if config.MaxResultBytes <= 0 {
		config.MaxResultBytes = defaultMaxResultBytes
	}
	if config.SubscriberBufferSize <= 0 {
		config.SubscriberBufferSize = defaultSubscriberBuffer
	}
	if config.MaxRetainedExecutions <= 0 {
		config.MaxRetainedExecutions = defaultMaxRetained
	}
	if config.ResultReadGrace <= 0 {
		config.ResultReadGrace = defaultResultReadGrace
	}
	return config, nil
}

func decodeRuntimeFrame(payload []byte) (runtimeFrame, error) {
	var frame runtimeFrame
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&frame); err != nil {
		return runtimeFrame{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return runtimeFrame{}, fmt.Errorf("runtime frame contains trailing data")
	}
	return frame, nil
}

func jsonObject(payload json.RawMessage) bool {
	if !json.Valid(payload) {
		return false
	}
	var object map[string]json.RawMessage
	return json.Unmarshal(payload, &object) == nil && object != nil
}

func newExecutionID() (ExecutionID, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := make([]byte, 36)
	hex.Encode(encoded[0:8], value[0:4])
	encoded[8] = '-'
	hex.Encode(encoded[9:13], value[4:6])
	encoded[13] = '-'
	hex.Encode(encoded[14:18], value[6:8])
	encoded[18] = '-'
	hex.Encode(encoded[19:23], value[8:10])
	encoded[23] = '-'
	hex.Encode(encoded[24:36], value[10:16])
	return ExecutionID(encoded), nil
}

func environmentMap(input map[string]string) []string {
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	output := make([]string, 0, len(keys))
	for _, key := range keys {
		output = append(output, key+"="+input[key])
	}
	return output
}

func cloneProfiles(input map[ExecutionKind]Profile) map[ExecutionKind]Profile {
	output := make(map[ExecutionKind]Profile, len(input))
	for kind, profile := range input {
		profile.AllowedTools = append(
			[]ToolCapability(nil),
			profile.AllowedTools...,
		)
		output[kind] = profile
	}
	return output
}

func cloneStringMap(input map[string]string) map[string]string {
	if input == nil {
		return map[string]string{}
	}
	output := make(map[string]string, len(input))
	for key, value := range input {
		output[key] = value
	}
	return output
}

func cloneOptionalStringMap(input map[string]string) map[string]string {
	if input == nil {
		return nil
	}
	return cloneStringMap(input)
}

func cloneRawMessage(input json.RawMessage) json.RawMessage {
	return append(json.RawMessage(nil), input...)
}

func closeProcessFiles(files ...*os.File) {
	for _, file := range files {
		if file != nil {
			_ = file.Close()
		}
	}
}
