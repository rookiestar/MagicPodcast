package airouting

import (
	"context"
	"time"

	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/openairesponses"
)

// Subscription uses the already authenticated host. No API client, key or
// reconstructed login token crosses this boundary.
type Subscription struct{ Runtime codexruntime.Runtime }

func (s Subscription) Run(ctx context.Context, req codexruntime.ExecutionRequest, delta func(string) error) (openairesponses.Result, error) {
	var out openairesponses.Result
	if s.Runtime == nil || req.Selection == nil {
		return out, ErrPaused
	}
	exec, err := s.Runtime.CreateExecution(ctx, req)
	if err != nil {
		return out, err
	}
	terminal := false
	defer func() {
		if !terminal {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = s.Runtime.CancelExecution(cleanup, exec.ID)
		}
	}()
	events, err := s.Runtime.SubscribeExecution(ctx, exec.ID)
	if err != nil {
		return out, err
	}
	for {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case ev, ok := <-events:
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if !ok || ev.Type == codexruntime.EventTerminal {
				snap, e := s.Runtime.GetExecution(ctx, exec.ID)
				if e != nil {
					return out, e
				}
				terminal = snap.Status.Terminal()
				if snap.Status != codexruntime.StatusCompleted || len(snap.Result) == 0 {
					return out, codexruntime.WithStructuredFailure(ErrPaused, snap.ErrorCode)
				}
				out.Data = snap.Result
				return out, nil
			}
			if p := ev.Progress; p != nil && req.AnalysisProgress != nil && (p.Category == codexruntime.CategoryReasoning || p.Category == codexruntime.CategoryPlan) {
				switch p.State {
				case codexruntime.ProgressStarted:
					req.AnalysisProgress(p.ActivityID, true)
				case codexruntime.ProgressCompleted, codexruntime.ProgressFailed:
					req.AnalysisProgress(p.ActivityID, false)
				}
			}
			if ev.Type == codexruntime.EventOutputDelta && ev.Text != "" && req.OutputProgress != nil {
				req.OutputProgress()
			}
			if ev.Type == codexruntime.EventOutputDelta && len(req.OutputSchema) == 0 && delta != nil {
				if e := delta(ev.Text); e != nil {
					return out, e
				}
			}
		}
	}
}
