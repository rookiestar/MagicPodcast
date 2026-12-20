package episodecopilot

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"magicpodcast/internal/codexruntime"
)

// Only internal operation names and timing data belong in these logs.
// Never log model input, generated text, runtime messages or source identifiers.
func (s *Service) startExecution(ctx context.Context, step string, request codexruntime.ExecutionRequest) (codexruntime.ExecutionSnapshot, error) {
	start := time.Now()
	var snapshot codexruntime.ExecutionSnapshot
	var err error
	if prepared := preparedStep(ctx, step, request); prepared != nil {
		snapshot, err = prepared.Start(ctx, request.Prompt, request.OutputSchema)
		slog.Debug("assistant prepared step", "step", step, "remaining_startup_ms", time.Since(start).Milliseconds())
	} else {
		snapshot, err = s.runtime.CreateExecution(ctx, request)
	}
	if err != nil {
		slog.Debug("assistant startup failed", "step", step, "elapsed_ms", time.Since(start).Milliseconds(), "code", codexruntime.ErrorCode(err), "reason", startupReason(err))
	}
	return snapshot, err
}

// Use host timestamps. A private draft may already have finished before
// the independent coverage check allows its subscriber to start reading.
type modelTiming struct {
	ready, first, terminal time.Time
}

func (m *modelTiming) observe(event codexruntime.Event) {
	switch event.Type {
	case codexruntime.EventStarted:
		m.ready = event.ObservedAt
	case codexruntime.EventOutputDelta:
		if m.first.IsZero() && event.Text != "" {
			m.first = event.ObservedAt
		}
	case codexruntime.EventTerminal:
		m.terminal = event.ObservedAt
	}
}

func elapsedMS(start, end time.Time) int64 {
	if start.IsZero() || end.Before(start) {
		return -1
	}
	return end.Sub(start).Milliseconds()
}

func (m *modelTiming) log(step string, created time.Time) {
	slog.Debug("assistant model timing", "step", step,
		"startup_ms", elapsedMS(created, m.ready),
		"first_delta_wait_ms", elapsedMS(m.ready, m.first),
		"generation_ms", elapsedMS(m.first, m.terminal),
		"total_ms", elapsedMS(created, m.terminal))
}

// Multiple preflight failures share the same public code. Only classify
// known local messages, never include a host-provided message in logs.
func startupReason(err error) string {
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	var rt *codexruntime.RuntimeError
	if errors.As(err, &rt) && rt.Code == codexruntime.ErrorRuntimeUnavailable {
		switch rt.SafeMessage {
		case "runtime host preflight timed out":
			return "preflight_timeout"
		case "runtime account check failed":
			return "sdk_account"
		case "runtime catalog check failed":
			return "sdk_catalog"
		case "runtime preflight failed":
			return "sdk_preflight"
		case "runtime host could not start":
			return "host_start"
		case "runtime host could not accept the execution":
			return "host_input"
		case "runtime isolation directory could not be created", "runtime working directory is unavailable":
			return "work_directory"
		}
	}
	return "other"
}
