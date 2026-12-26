package airouting

import (
	"context"
	"encoding/json"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/openairesponses"
)

// Task is supplied by the trusted job or question owner, never decoded from
// an HTTP payload. ID must survive redelivery. Missing bounds skip the API.
type Task struct {
	Available  func(codexruntime.Selection) bool
	ID, Grant  string
	Authorized func() bool
	InputBound func(codexruntime.ExecutionRequest) int64
	Dispatch   func(context.Context, Step) (Outcome, error)
}

// EpisodeCoverageStep checks local evidence before research or final generation.
const EpisodeCoverageStep = "episode_coverage"

type taskKey struct{}

func WithTask(ctx context.Context, t Task) context.Context {
	return context.WithValue(ctx, taskKey{}, t)
}
func FromContext(ctx context.Context) (Task, bool) {
	t, ok := ctx.Value(taskKey{}).(Task)
	return t, ok
}
func (t Task) Execute(ctx context.Context, step string, req codexruntime.ExecutionRequest, sel codexruntime.Selection, persona bool, output int64, delta func(string) error) (json.RawMessage, error) {
	if t.Dispatch == nil || t.ID == "" || step == "" || t.Authorized == nil || !t.Authorized() {
		return nil, ErrPaused
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	req.ModelProfile = sel.ID
	req.Selection = &sel
	var limit int64
	if t.InputBound != nil {
		limit = t.InputBound(req)
	}
	input := openairesponses.Input{ExecutionRequest: req, Authorized: t.Authorized}
	if len(req.OutputSchema) > 0 {
		input.Validate = func(raw json.RawMessage) error {
			var obj map[string]json.RawMessage
			if json.Unmarshal(raw, &obj) != nil || obj == nil {
				return openairesponses.ErrIncomplete
			}
			return nil // domain validation remains with the caller before publication
		}
	}
	out, err := t.Dispatch(ctx, Step{ID: t.ID + "/" + step, Grant: t.Grant, Input: input, Persona: persona, subscriptionOnly: step == EpisodeCoverageStep, InputLimit: limit, OutputLimit: output, Delta: delta})
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !t.Authorized() {
		return nil, ErrRevoked
	}
	return out.Data, nil
}

// Bind connects an already approved entry to the shared project router.
// The caller supplies a durable business operation ID and a live permission
// check. A capability check is read-only and does not spend a recovery probe.
func (r *Router) Bind(ctx context.Context, id, grant string, authorized func() bool, bound func(codexruntime.ExecutionRequest) int64) context.Context {
	task := Task{ID: id, Grant: grant, Authorized: authorized, InputBound: bound, Dispatch: r.Run}
	task.Available = func(sel codexruntime.Selection) bool {
		if r.Policy == nil || id == "" || authorized == nil || !authorized() {
			return false
		}
		step := Step{ID: id, Grant: grant}
		step.Input.Selection = &sel
		p := r.Policy(step)
		return r.Subscription != nil && p.Check(r.now(), r.Ledger, step, "subscription") == "" || r.API != nil && p.Check(r.now(), r.Ledger, step, "api") == ""
	}
	return WithTask(ctx, task)
}

type subscriptionOnlyKey struct{}

// SubscriptionOnly prevents this operation and any nested model step from using API credit.
func SubscriptionOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, subscriptionOnlyKey{}, true)
}

func (t Task) ExecuteSubscription(ctx context.Context, step string, req codexruntime.ExecutionRequest, sel codexruntime.Selection, persona bool, output int64, delta func(string) error) (json.RawMessage, error) {
	return t.Execute(SubscriptionOnly(ctx), step, req, sel, persona, output, delta)
}
