package episodecopilot

import (
	"context"
	"os"
	"time"
)

type coverageDecision struct {
	reason     string
	sufficient bool
	answer     string
	err        error
}

// coverageWithRetry starts a second check only when the selected model is slow.
// The original check keeps running. A retry can win only with a complete,
// directly quoted answer that has passed the same checks as the original.
func (s *Service) coverageWithRetry(ctx context.Context, workDir string, delay time.Duration, assess func(context.Context, string) coverageDecision) coverageDecision {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	primary := make(chan coverageDecision, 1)
	go func() { primary <- assess(work, workDir) }()

	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case result := <-primary:
		return result
	case <-ctx.Done():
		return coverageDecision{err: ctx.Err()}
	case <-timer.C:
	}

	var retry <-chan coverageDecision
	select {
	case s.comparisonDraft <- struct{}{}:
		result := make(chan coverageDecision, 1)
		retry = result
		go func() {
			defer func() { <-s.comparisonDraft }()
			retryCtx, stop := context.WithTimeout(work, 11*time.Second)
			defer stop()
			dir, err := os.MkdirTemp(s.workRoot, "persona-coverage-retry-")
			if err != nil {
				result <- coverageDecision{err: err}
				return
			}
			defer os.RemoveAll(dir)
			result <- assess(retryCtx, dir)
		}()
	default:
	}

	for {
		select {
		case result := <-primary:
			return result
		case result := <-retry:
			if result.err == nil && result.sufficient && result.answer != "" {
				return result
			}
			retry = nil
		case <-ctx.Done():
			return coverageDecision{err: ctx.Err()}
		}
	}
}
