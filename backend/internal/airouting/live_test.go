package airouting

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/codexruntime"
)

func TestControlledTrial(t *testing.T) {
	r, s := setup(t)
	now := time.Unix(20000, 0)
	r.Now = func() time.Time { return now }
	r.Ledger.Now = r.Now
	r.Ledger.TrialKey = "test-scope"
	live := newLive(r, t.TempDir())
	l := r.Ledger
	o := aibudget.Observation{Org: l.Org, Manual: true, Batch: "manual-400000", Observed: now.UnixMilli(), Expires: 400000000, Remaining: 29e6}
	require.NoError(t, l.Calibrate(ctx, o, now, 0))
	_, ok := FromContext(live.Bind(ctx, "first"))
	require.False(t, ok)
	require.ErrorIs(t, l.Approve(ctx, o.Observed), aibudget.ErrDenied)
	require.ErrorIs(t, l.Approve(ctx, o.Observed, "quick-fast"), aibudget.ErrDenied)
	require.ErrorIs(t, l.Approve(ctx, o.Observed, "ultrafast"), aibudget.ErrDenied)
	require.ErrorIs(t, l.Approve(ctx, o.Observed, "quick", "quick"), aibudget.ErrDenied)
	require.ErrorIs(t, l.Approve(ctx, o.Observed-1, "balanced"), aibudget.ErrDenied)
	_, err := l.ApproveProbes(ctx, o.Observed-1)
	require.ErrorIs(t, err, aibudget.ErrDenied)
	probes, err := l.ApproveProbes(ctx, o.Observed)
	require.NoError(t, err)
	grant, err := probes.Trial(ctx)
	require.NoError(t, err)
	require.NotEqual(t, l.TrialKey, grant.TrialKey)
	require.Equal(t, probes.TrialKey, grant.TrialKey)
	allowed, err := probes.ApprovedProfiles(ctx, grant)
	require.NoError(t, err)
	require.Empty(t, allowed)
	_, ok = FromContext(live.Bind(ctx, "during-probes"))
	require.False(t, ok)
	require.NoError(t, l.Approve(ctx, o.Observed, "balanced", "balanced-fast", "quick"))
	_, err = l.ApproveProbes(ctx, o.Observed)
	require.ErrorIs(t, err, aibudget.ErrDenied)
	task, ok := FromContext(live.Bind(ctx, "first"))
	require.True(t, ok)
	require.True(t, task.Available(*s.Input.Selection))
	require.False(t, task.Available(codexruntime.Selection{ID: "quick", Fast: true}))
	require.True(t, task.Available(codexruntime.Selection{ID: "quick"}))
	require.False(t, task.Available(codexruntime.Selection{ID: "deep"}))
	_, bound := FromContext(live.Bind(ctx, "identity/one"))
	require.False(t, bound)
	require.ErrorIs(t, l.Approve(ctx, o.Observed, "deep"), aibudget.ErrDenied)
	s.Grant = o.Batch
	now = now.Add(13 * time.Hour)
	out, e := r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "api", out.Channel)
	snap, e := l.Latest(ctx)
	require.NoError(t, e)
	require.False(t, snap.Stale)
	require.Positive(t, snap.PilotUsed)
	require.Equal(t, snap.Settled, snap.PilotUsed)
	req := aibudget.Request{ID: "hold", Step: "hold", Grant: o.Batch, Model: "gpt-6.1-terra", InputLimit: 10, OutputLimit: 100}
	require.ErrorIs(t, l.Reserve(ctx, req), aibudget.ErrDenied)
	req.Pilot = true
	require.NoError(t, l.Reserve(ctx, req))
	now = time.Unix(400000-aibudget.TrialGuard, 0)
	require.Error(t, l.Sent(ctx, req.ID))
	require.NoError(t, l.ReleaseUnsent(ctx, req.ID))
	s.ID = "cutoff"
	out, e = r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "subscription", out.Channel)
	now = time.Unix(100000, 0)
	s.ID = "too-large"
	s.InputLimit = 190000
	s.OutputLimit = 128000
	out, e = r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "subscription", out.Channel)
	require.Equal(t, "budget", out.Reason)
	require.NoError(t, l.PauseAPI(ctx, true))
	require.ErrorIs(t, l.Approve(ctx, o.Observed, "balanced"), aibudget.ErrDenied)
	s.ID = "stopped"
	s.InputLimit = 1000
	s.OutputLimit = 1000
	out, e = r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "subscription", out.Channel)
	speeds, e := l.Speeds(ctx)
	require.NoError(t, e)
	require.ElementsMatch(t, []aibudget.SpeedSummary{
		{Entry: "episode", Profile: "balanced", Fast: true, Channel: "API", Actual: "Standard", Attempts: 1},
		{Entry: "episode", Profile: "balanced", Fast: true, Channel: "subscription", Actual: "unknown", Attempts: 3},
	}, speeds)
	other := l
	other.Project = "not-bound"
	rows, e := other.Speeds(ctx)
	require.NoError(t, e)
	require.Empty(t, rows)
	r.Ledger.TrialKey = "rotated"
	_, ok = FromContext(live.Bind(ctx, "rotated"))
	require.False(t, ok)
}

func TestValidGrantKeyShape(t *testing.T) {
	cases := map[string]bool{
		"sk-proj-" + strings.Repeat("a", 150): true,
		"sk-svcacct-" + strings.Repeat("b", 150): true,
		"sk-proj-short":                          false,
		"sk-svcacct-short":                       false,
		"sk-None-" + strings.Repeat("c", 150):    false,
		"sk-" + strings.Repeat("d", 150):         false,
		"":                                       false,
		"sk-proj-" + strings.Repeat("a", 40) + " bad": false,
	}
	for key, want := range cases {
		if got := validGrantKeyShape(key); got != want {
			t.Fatalf("validGrantKeyShape(%q) = %v, want %v", key[:16]+"…", got, want)
		}
	}
}
