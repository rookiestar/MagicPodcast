package airouting

import (
	"context"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/aibudget"
	api "magicpodcast/internal/openairesponses"
	"strings"
	"testing"
	"time"
)

func TestAcceptanceInflight(t *testing.T) {
	r, s := setup(t)
	s.Input.Prompt = "sensitive-query-never-log"
	s.ID = "sensitive-route-never-log"
	r.API = func(c context.Context, i api.Input, limit int64, d func(string) error) (api.Result, error) {
		tx, cancel := context.WithTimeout(c, 2*time.Second)
		defer cancel()
		// Independent committed write on the same SQLite file while the mock is on the stack.
		require.NoError(t, r.Ledger.Adjust(tx, s.Grant, "audit", "operator", "external", 1))
		require.NoError(t, r.Ledger.PauseAPI(tx, true))
		return reply(nil)(c, i, limit, d)
	}
	out, e := r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "api", out.Channel)
	var row struct {
		Step, ActualTier, Receipt string
		Cost                      int64
	}
	require.NoError(t, r.Ledger.DB.Raw("select r.step,r.actual_tier,a.receipt,a.cost from ai_attempts a join ai_routes r on a.step=r.step").Scan(&row).Error)
	require.Equal(t, "default", row.ActualTier)
	require.Positive(t, row.Cost)
	require.False(t, strings.Contains(row.Step+row.Receipt, "sensitive"))
	s.ID = "later"
	out, e = r.Run(ctx, s)
	require.NoError(t, e)
	require.Equal(t, "subscription", out.Channel)
}
func TestAcceptanceManualRenew(t *testing.T) {
	r, _ := setup(t)
	l := r.Ledger
	l.TrialKey = "fixture"
	now := time.Unix(12000, 0)
	l.Now = func() time.Time { return now }
	for j, v := range []int64{29, 100, 12} {
		o := aibudget.Observation{Manual: true, Batch: []string{"one", "two", "three"}[j], Org: l.Org, Observed: now.UnixMilli(), Expires: now.Add(72 * time.Hour).UnixMilli(), Remaining: v * aibudget.Dollar}
		for range 3 {
			require.NoError(t, l.Calibrate(ctx, o, now, 0))
		}
		snap, e := l.Latest(ctx)
		require.NoError(t, e)
		require.EqualValues(t, []int64{28710000, 99000000, 11880000}[j], snap.Available)
		grant, e := l.Trial(ctx)
		require.NoError(t, e)
		require.Empty(t, grant.TrialKey)
		require.False(t, grant.Verified)
		require.ErrorIs(t, l.Approve(ctx, o.Observed-1, snap.Ceiling, "quick"), aibudget.ErrDenied)
		require.NoError(t, l.Approve(ctx, o.Observed, snap.Ceiling, "quick"))
		now = now.Add(73 * time.Hour)
	}
	var n int64
	require.NoError(t, l.DB.Table("ai_grants").Where("verified=0").Count(&n).Error)
	require.EqualValues(t, 3, n)
	require.NoError(t, l.DB.Table("ai_attempts").Count(&n).Error)
	require.Zero(t, n)
}
