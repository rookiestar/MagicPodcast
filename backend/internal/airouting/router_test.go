package airouting

import (
	"context"
	"fmt"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/database"
	api "magicpodcast/internal/openairesponses"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

var ctx = context.Background()

func setup(t *testing.T) (*Router, Step) {
	db, e := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.db")+"?_journal_mode=WAL&_busy_timeout=5000"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, e)
	conn, _ := db.DB()
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, database.ApplyMigrations(db))
	now := func() time.Time { return time.Unix(100, 0) }
	l := aibudget.Ledger{DB: db, Org: "org", Project: "project", Now: now}
	g := aibudget.Grant{ID: "g", Org: l.Org, Project: l.Project, Observed: 99, Expires: 10000, Remaining: 29e6, Ceiling: 500000, Verified: true}
	require.NoError(t, l.Activate(ctx, g))
	r := &Router{Ledger: l, Now: now, Policy: func(s Step) Policy {
		mode := "enabled"
		if s.Pilot {
			mode = "pilot"
		}
		sel := *s.Input.Selection
		return Policy{Mode: mode, Grant: g, pilotProtection: &grantProtection{org: l.Org, project: l.Project, grant: g.ID, through: g.Expires}, ProjectLimit: g.Ceiling, KeyLimit: g.Ceiling, Dedicated: true, HardLimitsEnforced: true, RechargeOff: true, NoPurchasedBalance: true, SharedSpendBounded: true, PlanOnly: true, Verified: map[Capability]bool{{"api", sel}: true, {"subscription", sel}: true}}
	}, API: reply(nil),
		Subscription: func(_ context.Context, v codexruntime.ExecutionRequest, _ func(string) error) (api.Result, error) {
			require.Equal(t, codexruntime.Selection{ID: "balanced", Fast: true}, *v.Selection)
			return api.Result{Data: []byte("{}")}, nil
		}}
	return r, Step{ID: "s", Grant: "g", InputLimit: 1000, OutputLimit: 1000, Input: api.Input{Authorized: func() bool { return true }, ExecutionRequest: codexruntime.ExecutionRequest{Selection: &codexruntime.Selection{ID: "balanced", Fast: true}, ToolRestriction: &codexruntime.ToolRestriction{}, Prompt: "sensitive"}}}
}
func reply(err error) func(context.Context, api.Input, int64, func(string) error) (api.Result, error) {
	return func(context.Context, api.Input, int64, func(string) error) (api.Result, error) {
		if err != nil {
			return api.Result{}, err
		}
		return api.Result{Usage: &aibudget.Usage{Input: 10, Output: 10}, Tier: "default", Data: []byte("{}")}, nil
	}
}
func TestBudgetLatency(t *testing.T) {
	r, s := setup(t)
	s.InputLimit = 20000
	s.OutputLimit = 6144
	var elapsed []time.Duration
	for i := 0; i < 100; i++ {
		s.ID = fmt.Sprint(i)
		start := time.Now()
		out, e := r.Run(ctx, s)
		elapsed = append(elapsed, time.Since(start))
		require.NoError(t, e)
		require.Equal(t, "subscription", out.Channel)
		require.Equal(t, "budget", out.Reason)
	}
	slices.Sort(elapsed)
	t.Log("P95", elapsed[94])
	require.Less(t, elapsed[94], 100*time.Millisecond)
	s.ID = "small"
	s.InputLimit = 1000
	s.OutputLimit = 1000
	out, e := r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "api", out.Channel)
	require.Equal(t, "default", out.Tier)
	_, e = r.Run(ctx, s)
	require.ErrorIs(t, e, aibudget.ErrConflict)
	s.ID = "unavailable"
	r.Policy = func(Step) Policy { return Policy{} }
	_, e = r.Run(ctx, s)
	require.ErrorIs(t, e, ErrFast)
	s.ID = "unavailablestandard"
	s.Input.Selection.Fast = false
	_, e = r.Run(ctx, s)
	require.ErrorIs(t, e, ErrPaused)
}
func TestPauses(t *testing.T) {
	r, s := setup(t)
	for _, v := range []struct {
		status      int
		code, scope string
	}{
		{429, "credit_balance_exhausted", "grant/g"}, {429, "organization_spend_limit_exceeded", "organization_spend_limit_exceeded"}, {429, "organization_usage_limit_exceeded", "organization_usage_limit_exceeded"}, {429, "project_spend_limit_exceeded", "project_spend_limit_exceeded"}, {429, "api_key_spend_limit_exceeded", "api_key_spend_limit_exceeded"}, {429, "rate_limit_exceeded", "rate"}, {429, "unknown", "review"}, {401, "invalid_api_key", "credentials"}, {403, "unknown", "credentials"}, {404, "model_not_found", "model/gpt-6.2-astra"}} {
		r.API = reply(&api.Failure{Status: v.status, Code: v.code, RetryAfter: 10 * time.Second})
		s.ID = fmt.Sprint(v)
		out, e := r.Run(ctx, s)
		require.NoError(t, e)
		require.Equal(t, "subscription", out.Channel)
		var scope string
		require.NoError(t, r.Ledger.DB.Raw("SELECT scope FROM ai_pauses").Scan(&scope).Error)
		require.Equal(t, v.scope, scope)
		r.API = reply(nil)
		s.ID += "2"
		out, e = r.Run(ctx, s)
		require.NoError(t, e)
		require.Equal(t, "subscription", out.Channel)
		require.NoError(t, r.Ledger.DB.Exec("DELETE FROM ai_pauses").Error)
	}
	var n int
	require.NoError(t, r.Ledger.DB.Raw("SELECT COUNT(*) FROM ai_routes WHERE api!='skipped' AND subscription='ok'").Scan(&n).Error)
	require.Equal(t, 10, n)
}
func TestRecovery(t *testing.T) {
	r, s := setup(t)
	for i, e := range []error{api.ErrTransport, &api.Failure{Status: 503}, context.DeadlineExceeded} {
		r.API = reply(e)
		s.ID = fmt.Sprint(i)
		_, err := r.Run(ctx, s)
		require.ErrorIs(t, err, ErrPending)
	}
	b, e := r.Ledger.Balance(ctx, "g")
	require.NoError(t, e)
	require.EqualValues(t, 300000, b.Pending)
	s.ID = "wait"
	out, e := r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "subscription", out.Channel)
	r.Now = func() time.Time { return time.Unix(400, 0) }
	first, e := r.admit("g", "m", "episode")
	require.NoError(t, e)
	require.Equal(t, "probe", first)
	second, e := r.admit("g", "m", "episode")
	require.NoError(t, e)
	require.Equal(t, "temporary", second)
	require.NoError(t, r.record(true, "temporary", "", "", "", 0))
	third, e := r.admit("g", "m", "episode")
	require.NoError(t, e)
	require.Equal(t, "temporary", third)
	r.Now = func() time.Time { return time.Unix(700, 0) }
	s.ID = "restored"
	r.API = reply(nil)
	out, e = r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "api", out.Channel)
}
func TestNeverReplay(t *testing.T) {
	r, s := setup(t)
	r.Subscription = func(context.Context, codexruntime.ExecutionRequest, func(string) error) (api.Result, error) {
		t.Fatal("replayed")
		return api.Result{}, nil
	}
	for i, err := range []error{api.ErrRefused, api.ErrIncomplete, context.Canceled, &api.Failure{Status: 400}} {
		s.ID = fmt.Sprint(i)
		r.API = reply(err)
		_, e := r.Run(ctx, s)
		require.Error(t, e)
	}
	s.ID = "revoked"
	allowed := true
	discarded := false
	s.Discard = func() { discarded = true }
	s.Input.Authorized = func() bool { return allowed }
	s.Delta = func(string) error { allowed = false; return nil }
	r.API = func(c context.Context, i api.Input, l int64, d func(string) error) (api.Result, error) {
		require.NoError(t, d("draft"))
		return reply(nil)(c, i, l, d)
	}
	out, e := r.Run(ctx, s)
	require.ErrorIs(t, e, ErrRevoked)
	require.Empty(t, out.Data)
	require.True(t, discarded)
	allowed = true
	s.ID = "partial"
	s.Delta = func(string) error { return nil }
	r.API = func(c context.Context, i api.Input, l int64, d func(string) error) (api.Result, error) {
		require.NoError(t, d("draft"))
		return api.Result{}, &api.Failure{Status: 429}
	}
	_, e = r.Run(ctx, s)
	require.ErrorIs(t, e, api.ErrIncomplete)
}

func TestPilotChannelIsolation(t *testing.T) {
	r, _ := setup(t)
	require.NoError(t, r.Ledger.DB.Exec("UPDATE ai_grants SET ceiling=27000000").Error)
	calls := map[string]int{}
	r.API = func(_ context.Context, i api.Input, limit int64, _ func(string) error) (api.Result, error) {
		calls["api"]++
		require.EqualValues(t, 1000, limit)
		require.NotNil(t, i.ToolRestriction)
		require.Empty(t, i.ToolRestriction.Allowed)
		return api.Result{Data: []byte(`{"text":"OK"}`), Usage: &aibudget.Usage{Input: 10, Output: 1}, Tier: "default"}, nil
	}
	r.Subscription = func(_ context.Context, i codexruntime.ExecutionRequest, _ func(string) error) (api.Result, error) {
		calls["subscription"]++
		return api.Result{Data: []byte(`{"text":"OK"}`)}, nil
	}
	for _, id := range []codexruntime.ModelProfileID{"quick", "balanced", "deep"} {
		for _, fast := range []bool{false, true} {
			for _, channel := range []string{"api", "subscription"} {
				out, e := r.Pilot(ctx, "test", "g", channel, t.TempDir(), codexruntime.Selection{ID: id, Fast: fast}, fast)
				require.NoError(t, e)
				require.Equal(t, channel, out.Channel)
			}
		}
	}
	r.API = reply(&api.Failure{Status: 401})
	_, e := r.Pilot(ctx, "denied", "g", "api", "", codexruntime.Selection{ID: "quick"}, false)
	require.ErrorIs(t, e, ErrPaused)
	require.Equal(t, map[string]int{"api": 6, "subscription": 6}, calls)
}

func TestStrictPolicy(t *testing.T) {
	r, s := setup(t)
	for _, invalidate := range []func(*Policy){
		func(p *Policy) { p.pilotProtection = nil }, func(p *Policy) { p.Grant.Verified = false }, func(p *Policy) { p.Grant.Org = "other" }, func(p *Policy) { p.Grant.Expires = 100 }, func(p *Policy) { p.Grant.Frozen = true },
		func(p *Policy) { p.Dedicated = false }, func(p *Policy) { p.HardLimitsEnforced = false }, func(p *Policy) { p.RechargeOff = false }, func(p *Policy) { p.NoPurchasedBalance = false }, func(p *Policy) { p.SharedSpendBounded = false },
		func(p *Policy) { p.ProjectLimit = 0 }, func(p *Policy) { p.KeyLimit++ }, func(p *Policy) { p.Verified = nil }, func(p *Policy) { p.Mode = "subscription" },
	} {
		p := r.Policy(s)
		invalidate(&p)
		require.NotEmpty(t, p.Check(r.now(), r.Ledger, s, "api"))
	}
	p := r.Policy(s)
	p.Grant.Expires = 100000
	p.PlanOnly = false
	require.Equal(t, "snapshot_expired", p.Check(time.Unix(44000, 0), r.Ledger, s, "api"))
	require.Equal(t, "plan_unknown", p.Check(r.now(), r.Ledger, s, "subscription"))
	old := r.Policy
	calls := 0
	r.Policy = func(s Step) Policy {
		calls++
		if calls > 2 {
			return Policy{}
		}
		return old(s)
	}
	r.API = func(context.Context, api.Input, int64, func(string) error) (api.Result, error) {
		t.Fatal("sent after stop")
		return api.Result{}, nil
	}
	_, e := r.Run(ctx, s)
	require.ErrorIs(t, e, ErrFast)
	b, e := r.Ledger.Balance(ctx, "g")
	require.NoError(t, e)
	require.Zero(t, b.Held)
}

func TestNoGrantGuaranteeNoPilot(t *testing.T) {
	r, _ := setup(t)
	base := r.Policy
	r.API = func(context.Context, api.Input, int64, func(string) error) (api.Result, error) {
		t.Fatal("unprotected API dispatch")
		return api.Result{}, nil
	}
	r.Subscription = func(context.Context, codexruntime.ExecutionRequest, func(string) error) (api.Result, error) {
		t.Fatal("pilot fallback")
		return api.Result{}, nil
	}
	for _, tc := range []struct {
		name, reason string
		change       func(*Policy)
	}{
		{"missing", "grant_only_unverified", func(p *Policy) { p.pilotProtection = nil }},
		{"wrong org", "grant_only_unverified", func(p *Policy) { p.pilotProtection.org = "another" }},
		{"wrong project", "grant_only_unverified", func(p *Policy) { p.pilotProtection.project = "another" }},
		{"old grant", "grant_only_unverified", func(p *Policy) { p.pilotProtection.grant = "old" }},
		{"expired proof", "grant_only_unverified", func(p *Policy) { p.pilotProtection.through = 250 }},
		{"near expiry", "grant_window_too_short", func(p *Policy) { p.Grant.Expires = 250 }},
		{"recharge", "additional_charge_risk", func(p *Policy) { p.RechargeOff = false }},
		{"purchased", "additional_charge_risk", func(p *Policy) { p.NoPurchasedBalance = false }},
		{"shared", "additional_charge_risk", func(p *Policy) { p.SharedSpendBounded = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.Policy = func(s Step) Policy { p := base(s); tc.change(&p); return p }
			out, err := r.Pilot(ctx, tc.name, "g", "api", "", codexruntime.Selection{ID: "quick"}, false)
			require.ErrorIs(t, err, ErrPaused)
			require.Equal(t, tc.reason, out.Reason)
		})
	}
	b, err := r.Ledger.Balance(ctx, "g")
	require.NoError(t, err)
	require.Zero(t, b.PilotUsed)
	var n int64
	require.NoError(t, r.Ledger.DB.Table("ai_attempts").Count(&n).Error)
	require.Zero(t, n)
}

func TestOperatorStopSurvivesRestartAndLateReceipt(t *testing.T) {
	r, s := setup(t)
	started, finish := make(chan struct{}), make(chan struct{})
	r.API = func(c context.Context, in api.Input, n int64, f func(string) error) (api.Result, error) {
		close(started)
		<-finish
		return reply(nil)(c, in, n, f)
	}
	done := make(chan error, 1)
	go func(step Step) { _, err := r.Run(ctx, step); done <- err }(s)
	<-started
	// Already reserved, but not yet dispatched at the moment of the stop.
	req := aibudget.Request{ID: "held", Grant: s.Grant, Step: "held", Model: "gpt-6.1-terra", InputLimit: 10, OutputLimit: 10}
	require.NoError(t, r.Ledger.Reserve(ctx, req))
	require.NoError(t, r.Ledger.PauseAPI(ctx, true))
	close(finish)
	require.NoError(t, <-done)
	require.ErrorIs(t, r.Ledger.Sent(ctx, req.ID), aibudget.ErrConflict)
	require.NoError(t, r.Ledger.ReleaseUnsent(ctx, req.ID))
	b, err := r.Ledger.Balance(ctx, s.Grant)
	require.NoError(t, err)
	require.Positive(t, b.Settled)
	require.Zero(t, b.Held)
	restarted := &Router{Ledger: r.Ledger, Policy: r.Policy, Now: r.Now, API: r.API, Subscription: r.Subscription}
	s.ID = "next"
	out, err := restarted.Run(ctx, s)
	require.NoError(t, err)
	require.Equal(t, "subscription", out.Channel)
	require.Equal(t, "operator_stop", out.Reason)
}

func TestPublicResearchRemainsSubscriptionOnly(t *testing.T) {
	r, s := setup(t)
	r.API = func(context.Context, api.Input, int64, func(string) error) (api.Result, error) {
		t.Fatal("unexpected research API")
		return api.Result{}, nil
	}
	s.Input.ToolRestriction.Allowed = []codexruntime.ToolCapability{codexruntime.ToolWebSearch}
	for i, fast := range []bool{false, true} {
		s.ID = fmt.Sprintf("research-%d", i)
		s.Input.Selection.Fast = fast
		r.Subscription = func(_ context.Context, req codexruntime.ExecutionRequest, _ func(string) error) (api.Result, error) {
			require.Equal(t, fast, req.Selection.Fast)
			return api.Result{Data: []byte("{}")}, nil
		}
		out, err := r.Run(ctx, s)
		require.NoError(t, err)
		require.Equal(t, "subscription", out.Channel)
	}
	var count int64
	require.NoError(t, r.Ledger.DB.Table("ai_attempts").Count(&count).Error)
	require.Zero(t, count)
}

func TestScopedSubscriptionOnly(t *testing.T) {
	r, s := setup(t)
	require.ErrorIs(t, r.Ledger.OnlySubscription(ctx, "invalid"), aibudget.ErrDenied)
	require.NoError(t, r.Ledger.OnlySubscription(ctx, "episode"))
	out, err := r.Run(ctx, s)
	require.NoError(t, err)
	require.Equal(t, "subscription_only", out.Reason)
	require.Equal(t, "subscription", out.Channel)
	s.ID = "persona"
	s.Persona = true
	out, err = r.Run(ctx, s)
	require.NoError(t, err)
	require.Equal(t, "api", out.Channel)
	entries, err := r.Ledger.Entries(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 4)
	require.Equal(t, "episode", entries[0].Entry)
	require.True(t, entries[0].Restricted)
	require.EqualValues(t, 1, entries[0].Subscription)
	require.Zero(t, entries[0].API)
	require.Equal(t, "persona", entries[2].Entry)
	require.Positive(t, entries[2].Cost)
	require.EqualValues(t, 1, entries[2].API)
	foreign := r.Ledger
	foreign.Project = "other"
	rows, err := foreign.Entries(ctx)
	require.NoError(t, err)
	for _, row := range rows {
		require.Zero(t, row.Cost)
		require.Zero(t, row.API)
		require.Zero(t, row.Subscription)
	}
}

func TestNoGrantGuaranteeInEnabledMode(t *testing.T) {
	r, s := setup(t)
	orig := r.Policy
	r.Policy = func(step Step) Policy { p := orig(step); p.pilotProtection = nil; return p }
	r.API = func(context.Context, api.Input, int64, func(string) error) (api.Result, error) {
		t.Fatal("unprotected dispatch")
		return api.Result{}, nil
	}
	out, err := r.Run(ctx, s)
	require.NoError(t, err)
	require.Equal(t, "grant_only_unverified", out.Reason)
	require.Equal(t, "subscription", out.Channel)
}

func TestBackgroundAndAnswerStepsPreserveSelection(t *testing.T) {
	for _, sel := range []codexruntime.Selection{{ID: "identity"}, {ID: "synthesis"}, {ID: "quick"}, {ID: "quick", Fast: true}, {ID: "balanced"}, {ID: "balanced", Fast: true}, {ID: "deep"}, {ID: "deep", Fast: true}} {
		t.Run(fmt.Sprint(sel), func(t *testing.T) {
			r, s := setup(t)
			var channels []string
			r.API = func(ctx context.Context, in api.Input, limit int64, delta func(string) error) (api.Result, error) {
				require.Equal(t, sel, *in.Selection)
				channels = append(channels, "api")
				if len(channels) > 1 {
					return api.Result{}, &api.Failure{Status: 429, Code: "credit_balance_exhausted"}
				}
				return reply(nil)(ctx, in, limit, delta)
			}
			r.Subscription = func(_ context.Context, in codexruntime.ExecutionRequest, _ func(string) error) (api.Result, error) {
				require.Equal(t, sel, *in.Selection)
				channels = append(channels, "subscription")
				return api.Result{Data: []byte("{}")}, nil
			}
			task := Task{ID: "job", Grant: s.Grant, Authorized: func() bool { return true }, InputBound: func(codexruntime.ExecutionRequest) int64 { return 1000 }, Dispatch: r.Run}
			req := s.Input.ExecutionRequest
			for _, id := range []string{"first", "second", "final"} {
				_, err := task.Execute(ctx, id, req, sel, false, 1000, nil)
				require.NoError(t, err)
			}
			_, err := task.Execute(ctx, "second", req, sel, false, 1000, nil)
			require.ErrorIs(t, err, aibudget.ErrConflict)
			require.Equal(t, []string{"api", "api", "subscription", "subscription"}, channels)
			b, err := r.Ledger.Balance(ctx, s.Grant)
			require.NoError(t, err)
			require.Positive(t, b.Settled)
			require.Zero(t, b.Held)
			require.Zero(t, b.Pending)
		})
	}
}
func TestSynthesisReservationExample(t *testing.T) {
	amount, err := (aibudget.Request{Model: "gpt-6.1-terra", InputLimit: 132000, OutputLimit: 15000}).ReserveCost()
	require.NoError(t, err)
	require.EqualValues(t, 240000, amount)
}

func TestUnsentFallbackAndOutstandingCharge(t *testing.T) {
	r, s := setup(t)
	r.API = reply(api.ErrTransport)
	_, err := r.Run(ctx, s)
	require.ErrorIs(t, err, ErrPending)
	_, err = r.Run(ctx, s)
	require.ErrorIs(t, err, aibudget.ErrConflict)
	before, err := r.Ledger.Balance(ctx, "g")
	require.NoError(t, err)
	require.Positive(t, before.Pending)
	s.ID = "new-question"
	r.API = reply(api.ErrNotSent)
	out, err := r.Run(ctx, s)
	require.NoError(t, err)
	require.Equal(t, "not_sent", out.Reason)
	require.Equal(t, "subscription", out.Channel)
	_, err = r.Run(ctx, s)
	require.ErrorIs(t, err, aibudget.ErrConflict)
	after, err := r.Ledger.Balance(ctx, "g")
	require.NoError(t, err)
	require.Equal(t, before, after)
	s.ID = "another-question"
	r.API = reply(nil)
	out, err = r.Run(ctx, s)
	require.NoError(t, err)
	require.Equal(t, "api", out.Channel)
}

func TestMissingReceiptIsNotOrdinaryRetry(t *testing.T) {
	r, s := setup(t)
	r.API = reply(api.ErrIncomplete)
	_, err := r.Run(ctx, s)
	require.ErrorIs(t, err, ErrPending)
	s.ID = "partial"
	var text string
	s.Delta = func(v string) error { text += v; return nil }
	r.API = func(_ context.Context, _ api.Input, _ int64, d func(string) error) (api.Result, error) {
		require.NoError(t, d("valid paragraph"))
		return api.Result{}, api.ErrIncomplete
	}
	_, err = r.Run(ctx, s)
	require.ErrorIs(t, err, ErrPending)
	require.Equal(t, "valid paragraph", text)
	b, err := r.Ledger.Balance(ctx, "g")
	require.NoError(t, err)
	require.EqualValues(t, 200000, b.Pending)
}

func TestEpisodeCoverageDoesNotReserveAPIGrant(t *testing.T) {
	r, s := setup(t)
	r.API = func(context.Context, api.Input, int64, func(string) error) (api.Result, error) {
		t.Fatal("local evidence check used API")
		return api.Result{}, nil
	}
	task := Task{ID: "question", Grant: s.Grant, Dispatch: r.Run, Authorized: s.Input.Authorized,
		InputBound: func(codexruntime.ExecutionRequest) int64 { return s.InputLimit }}
	require.Empty(t, r.Policy(s).Check(r.now(), r.Ledger, s, "api"))
	_, err := task.Execute(ctx, EpisodeCoverageStep, s.Input.ExecutionRequest, *s.Input.Selection, false, s.OutputLimit, nil)
	require.NoError(t, err)
	var count int64
	require.NoError(t, r.Ledger.DB.Table("ai_attempts").Count(&count).Error)
	require.Zero(t, count)
}

func TestOptionalEpisodeCoverageDoesNotRejectFastAPISelection(t *testing.T) {
	r, step := setup(t)
	r.Subscription = nil
	sel := *step.Input.Selection
	require.True(t, sel.Fast)
	task, ok := FromContext(r.Bind(ctx, "question", step.Grant, step.Input.Authorized,
		func(codexruntime.ExecutionRequest) int64 { return step.InputLimit }))
	require.True(t, ok)
	require.True(t, task.Available(sel))
	_, err := task.Execute(ctx, EpisodeCoverageStep, step.Input.ExecutionRequest, sel, false, step.OutputLimit, nil)
	require.ErrorIs(t, err, ErrPaused)
	_, err = task.Execute(ctx, "answer", step.Input.ExecutionRequest, sel, false, step.OutputLimit, nil)
	require.NoError(t, err)
}

func TestTotalOnlyUsageKeepsCostPending(t *testing.T) {
	r, s := setup(t)
	total := int64(21)
	r.API = func(context.Context, api.Input, int64, func(string) error) (api.Result, error) {
		return api.Result{TotalTokens: &total}, api.ErrIncomplete
	}
	_, err := r.Run(ctx, s)
	require.ErrorIs(t, err, ErrPending)
	b, err := r.Ledger.Balance(ctx, s.Grant)
	require.NoError(t, err)
	require.Zero(t, b.Settled)
	require.Positive(t, b.Pending)
	rows, err := r.Ledger.Usage(ctx)
	require.NoError(t, err)
	require.Contains(t, rows, aibudget.UsageSummary{Entry: "episode", Tokens: total, State: aibudget.UsageFull})
}

func TestSubscriptionOnlyContextNeverSpendsCredit(t *testing.T) {
	r, step := setup(t)
	out, err := r.Run(SubscriptionOnly(ctx), step)
	require.NoError(t, err)
	require.Equal(t, "subscription", out.Channel)
	r.Subscription = nil
	step.ID += "-unavailable"
	_, err = r.Run(SubscriptionOnly(ctx), step)
	require.Error(t, err)
	rows, err := r.Ledger.Entries(ctx)
	require.NoError(t, err)
	for _, row := range rows {
		require.Zero(t, row.API)
		require.Zero(t, row.Cost)
	}
}
