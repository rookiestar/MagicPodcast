// Package airouting owns dispatch for one logical step. Callers must disable
// their own speculative execution and retries before opting in.
package airouting

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/openairesponses"
)

var (
	ErrPaused  = errors.New("两条通道均不可用，请检查额度及登录状态")
	ErrFast    = errors.New("Fast 暂不可用，请取消勾选后再发送")
	ErrPending = errors.New("请求状态待确认，请勿重复提交")
	ErrRevoked = errors.New("来源已撤销")
)

type Router struct {
	Ledger       aibudget.Ledger
	API          func(context.Context, openairesponses.Input, int64, func(string) error) (openairesponses.Result, error)
	Subscription func(context.Context, codexruntime.ExecutionRequest, func(string) error) (openairesponses.Result, error)
	// Current permissions are rechecked at dispatch, including strict billing safeguards.
	Policy   func(Step) Policy
	Now      func() time.Time
	mu       sync.Mutex
	failures int
	probe    bool
}
type Step struct {
	pilotChannel            string
	subscriptionOnly        bool
	Persona                 bool
	ID                      string
	Grant                   string
	Input                   openairesponses.Input
	InputLimit, OutputLimit int64
	Pilot                   bool
	Delta                   func(string) error
	Discard                 func()
}
type Outcome struct {
	openairesponses.Result
	Channel, Reason string
}

func (r *Router) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func classify(err error) (reason, scope string, switchOK, rejected bool) {
	if errors.Is(err, openairesponses.ErrNotSent) {
		return "not_sent", "", true, true
	}
	if errors.Is(err, openairesponses.ErrIncomplete) {
		return "incomplete", "", false, false
	}
	if errors.Is(err, openairesponses.ErrRefused) {
		return "refused", "", false, false
	}
	var f *openairesponses.Failure
	if errors.As(err, &f) {
		switch f.Status {
		case 429:
			switch f.Code {
			case "credit_balance_exhausted":
				return f.Code, "grant", true, true
			case "organization_spend_limit_exceeded", "organization_usage_limit_exceeded", "project_spend_limit_exceeded", "api_key_spend_limit_exceeded":
				return f.Code, f.Code, true, true
			case "rate_limit_exceeded":
				return f.Code, "rate", true, true
			default:
				return "unknown_429", "review", true, true
			}
		case 401, 403, 404:
			if f.Code == "model_not_found" {
				return f.Code, "model", true, true
			}
			return "credentials", "credentials", true, true
		case 400, 422:
			return "invalid", "", false, true
		}
		if f.Status >= 500 {
			return "temporary", "", false, false
		}
	}
	if errors.Is(err, openairesponses.ErrTransport) || errors.Is(err, context.DeadlineExceeded) {
		return "temporary", "", false, false
	}
	return "stopped", "", false, false
}

// A persisted pause is cleared only with verified evidence by the control plane.
// A single Router is shared by all entries for the dedicated project.
func (r *Router) admit(grant, model, entry string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var p struct {
		Reason, Scope string
		UntilUnix     int64
	}
	db := r.Ledger.DB.Raw(`SELECT * FROM ai_pauses WHERE scope NOT LIKE 'qualification/%' AND (scope NOT LIKE 'entry/%' OR scope=?) AND (scope NOT LIKE 'grant/%' OR scope=?)
 AND (scope NOT LIKE 'model/%' OR scope=?) AND (scope!='rate' OR until_unix>?)
 ORDER BY until_unix LIMIT 1`, "entry/"+entry, "grant/"+grant, "model/"+model, r.now().Unix()).Scan(&p)
	if db.Error != nil {
		return "", db.Error
	}
	if p.Scope == "temporary" && p.UntilUnix <= r.now().Unix() && !r.probe {
		r.probe = true
		return "probe", nil
	}
	return p.Reason, nil
}
func (r *Router) record(probe bool, reason, scope, grant, model string, wait time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if probe {
		r.probe = false
	}
	if reason == "skipped" {
		return nil
	}
	until := int64(0)
	if reason == "temporary" || reason == "not_sent" {
		r.failures++
		if r.failures < 3 && !probe {
			return nil
		}
		scope = "temporary"
		until = r.now().Add(5 * time.Minute).Unix()
	} else {
		r.failures = 0
		if probe && reason == "ok" {
			return r.Ledger.DB.Exec("DELETE FROM ai_pauses WHERE scope='temporary'").Error
		}
	}
	switch scope {
	case "":
		return nil
	case "model":
		scope += "/" + model
	case "grant":
		scope += "/" + grant
	case "rate":
		until = r.now().Add(max(wait, time.Second)).Unix() + 1
	}
	return r.Ledger.DB.Exec(`INSERT INTO ai_pauses(scope,reason,until_unix) VALUES(?,?,?)
 ON CONFLICT(scope) DO UPDATE SET reason=excluded.reason,until_unix=max(until_unix,excluded.until_unix)`, scope, reason, until).Error
}

func (r *Router) Run(ctx context.Context, s Step) (out Outcome, err error) {
	if ctx.Value(subscriptionOnlyKey{}) == true {
		s.subscriptionOnly = true
	}
	if s.ID == "" || s.Input.Selection == nil || s.Input.Authorized == nil || r.Policy == nil {
		return out, openairesponses.ErrInvalid
	}
	sel := *s.Input.Selection
	s.Input.Selection = &sel
	profile, ok := sel.Resolve()
	if !ok || s.Input.ModelProfile != "" && s.Input.ModelProfile != sel.ID {
		return out, openairesponses.ErrInvalid
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if !s.Input.Authorized() {
		return out, ErrRevoked
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(s.ID)))
	db := r.Ledger.DB
	entry := "episode"
	switch sel.ID {
	case codexruntime.IdentityProfile, codexruntime.SynthesisProfile:
		entry = string(sel.ID)
	default:
		if s.Persona {
			entry = "persona"
		}
	}
	claim := db.WithContext(ctx).Exec("INSERT INTO ai_routes(step,org,project,entry,profile,fast,created) VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING", id, r.Ledger.Org, r.Ledger.Project, entry, sel.ID, sel.Fast, r.now().Unix())
	if claim.Error != nil {
		return out, claim.Error
	}
	if claim.RowsAffected != 1 {
		return out, aibudget.ErrConflict
	}
	visible := false
	delta := func(v string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.Input.Authorized() {
			return ErrRevoked
		}
		if s.Delta != nil && v != "" {
			visible = true
			return s.Delta(v)
		}
		return nil
	}
	defer func() {
		if !s.Input.Authorized() {
			if s.Discard != nil {
				s.Discard()
			}
			err = ErrRevoked
		} else if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			out.Data = nil
		}
	}()
	out.Reason = r.Policy(s).Check(r.now(), r.Ledger, s, "api")
	if r.API == nil || s.subscriptionOnly {
		out.Reason = "disabled"
	}
	if s.pilotChannel != "subscription" && out.Reason == "" {
		reason, e := r.admit(s.Grant, profile.Model, entry)
		if e != nil {
			return out, e
		}
		out.Reason = reason
		if reason == "" || reason == "probe" {
			retry, e := r.attempt(ctx, s, id, profile.Model, delta, reason == "probe", &out)
			if e != nil || !retry {
				return out, e
			}
			if visible {
				return out, openairesponses.ErrIncomplete
			}
		}
	}
	if e := db.Exec("UPDATE ai_routes SET reason=? WHERE step=?", out.Reason, id).Error; e != nil {
		return out, e
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if !s.Input.Authorized() {
		return out, ErrRevoked
	}
	if s.pilotChannel == "api" {
		return out, ErrPaused
	}
	if r.Subscription == nil || r.Policy(s).Check(r.now(), r.Ledger, s, "subscription") != "" {
		// An optional subscription-only check cannot decide availability
		// for the separately authorized answer step.
		if sel.Fast && !s.subscriptionOnly {
			return out, ErrFast
		}
		return out, ErrPaused
	}
	if e := db.Exec("UPDATE ai_routes SET subscription='started' WHERE step=?", id).Error; e != nil {
		return out, e
	}
	out.Channel = "subscription"
	out.Result, err = r.Subscription(ctx, s.Input.ExecutionRequest, delta)
	if err == nil && len(out.Data) == 0 {
		err = openairesponses.ErrIncomplete
	}
	if err == nil && s.Input.Validate != nil && s.Input.Validate(out.Data) != nil {
		err = openairesponses.ErrIncomplete
	}
	state := "ok"
	if err != nil {
		state = "failed"
	}
	if e := db.Exec("UPDATE ai_routes SET subscription=? WHERE step=?", state, id).Error; e != nil {
		return out, e
	}
	return out, err
}

func (r *Router) attempt(ctx context.Context, s Step, id, model string, delta func(string) error, probe bool, out *Outcome) (bool, error) {
	l := r.Ledger
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	recorded := false
	defer func() {
		if probe && !recorded {
			r.record(true, "skipped", "", "", "", 0)
		}
	}()
	policy := r.Policy(s)
	if why := policy.Check(r.now(), l, s, "api"); why != "" {
		out.Reason = why
		return true, nil
	}
	req := aibudget.Request{
		ID: id, Step: id, Grant: s.Grant, Model: model,
		Fast: s.Input.Selection.Fast, Pilot: s.Pilot || !policy.Grant.Verified,
		AllocationLimit: min(policy.ProjectLimit, policy.KeyLimit, policy.Grant.Ceiling),
		InputLimit:      s.InputLimit, OutputLimit: s.OutputLimit,
		Tools: s.Input.ToolRestriction == nil || len(s.Input.ToolRestriction.Allowed) > 0 || len(s.Input.RequiredCapabilities) > 0,
	}
	if e := l.Reserve(ctx, req); e != nil {
		if errors.Is(e, aibudget.ErrDenied) || errors.Is(e, aibudget.ErrFrozen) || errors.Is(e, aibudget.ErrPrice) {
			out.Reason = "budget"
			return true, nil
		}
		return false, e
	}
	current := r.Policy(s)
	if current.Check(r.now(), l, s, "api") != "" || min(current.ProjectLimit, current.KeyLimit, current.Grant.Ceiling) < req.AllocationLimit || !s.Input.Authorized() || ctx.Err() != nil {
		out.Reason = "disabled"
		return true, l.ReleaseUnsent(cleanup, id)
	}
	if e := l.Sent(ctx, id); e != nil {
		releaseErr := l.ReleaseUnsent(cleanup, id)
		if releaseErr == nil && (errors.Is(e, aibudget.ErrConflict) || errors.Is(e, aibudget.ErrDenied)) {
			out.Reason = "dispatch_blocked"
			return true, nil
		}
		return false, errors.Join(e, releaseErr)
	}
	out.Channel = "api"
	result, callErr := r.API(ctx, s.Input, s.OutputLimit, delta)
	out.Result = result
	reason, scope, retry, rejected := classify(callErr)
	if callErr == nil {
		reason = "ok"
	}
	var wait time.Duration
	var failure *openairesponses.Failure
	if errors.As(callErr, &failure) {
		wait = failure.RetryAfter
	}
	recorded = true
	pauseErr := r.record(probe, reason, scope, s.Grant, model, wait)
	var billErr error
	switch {
	case result.Usage != nil:
		billErr = l.Settle(cleanup, id, *result.Usage)
	case result.TotalTokens != nil:
		billErr = l.UnknownWithTotal(cleanup, id, *result.TotalTokens)
	case rejected:
		billErr = l.Rejected(cleanup, id)
	default:
		billErr = l.Unknown(cleanup, id)
	}
	out.Reason = reason
	auditErr := l.DB.Exec("UPDATE ai_routes SET api=?,reason=?,actual_tier=? WHERE step=?", reason, reason, result.Tier, id).Error
	if e := errors.Join(pauseErr, billErr, auditErr); e != nil {
		return false, e
	}
	if retry {
		return true, nil
	}
	if result.Usage == nil && !rejected && !errors.Is(callErr, context.Canceled) {
		return false, ErrPending
	}
	return false, callErr
}
