package aibudget

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestCalibration(t *testing.T) {
	l, g, r := fixture(t)
	now := time.Unix(100, 0)
	o := Observation{Org: l.Org, Batch: g.ID, Observed: now.UnixMilli(), Expires: 110000, Remaining: 29 * Dollar}
	apply := func(ob Observation, settled int64) error { return l.Calibrate(ctx, ob, now, settled) }
	snapshot := func() *Snapshot { s, e := l.Latest(ctx); require.NoError(t, e); return s }
	require.Nil(t, snapshot())
	require.NoError(t, apply(o, 0))
	require.NoError(t, apply(o, 0))
	require.EqualValues(t, 28710000, snapshot().Available)
	r.Pilot = true
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.Sent(ctx, r.ID))
	require.NoError(t, l.Settle(ctx, r.ID, Usage{Input: 20000, Output: 2000}))
	s := snapshot()
	require.EqualValues(t, 280000, s.Settled)
	o.Observed++
	o.Remaining -= s.Settled
	require.NoError(t, apply(o, s.Settled))
	require.EqualValues(t, 28430000, snapshot().Available)
	o.Observed++
	o.Remaining = 12 * Dollar
	require.NoError(t, apply(o, s.Settled))
	require.EqualValues(t, 11710000, snapshot().Available)
	for _, mutate := range []func(*Observation){func(x *Observation) { x.Remaining++ }, func(x *Observation) { x.Org = "wrong" }, func(x *Observation) { x.Expires += 1000 }, func(x *Observation) { x.Observed -= 10 }, func(x *Observation) { x.Batch = "another" }, func(x *Observation) { x.Expires = 0 }} {
		bad := o
		bad.Observed++
		mutate(&bad)
		require.Error(t, apply(bad, s.Settled))
		require.EqualValues(t, 11710000, snapshot().Available)
	}
	r.ID = "unknown"
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.Sent(ctx, r.ID))
	require.NoError(t, l.Unknown(ctx, r.ID))
	now = time.Unix(111, 0)
	l.Now = func() time.Time { return now }
	require.True(t, snapshot().Expired)
	o.Batch = "new"
	o.Expires = 100000000
	o.Observed = now.UnixMilli()
	o.Remaining = 100 * Dollar
	require.NoError(t, apply(o, 0))
	require.EqualValues(t, 99*Dollar-445760, snapshot().Available)
	require.EqualValues(t, 0, snapshot().PilotUsed)
	now = now.Add(13 * time.Hour)
	require.True(t, snapshot().Stale)
	require.Zero(t, snapshot().Available)
}

func TestSettlementDuringGrantReadRemainsCovered(t *testing.T) {
	l, g, r := fixture(t)
	start := time.Unix(100, 0)
	o := Observation{Org: l.Org, Batch: g.ID, Observed: start.UnixMilli(), Expires: 110000, Remaining: 12 * Dollar}
	require.NoError(t, l.Calibrate(ctx, o, start, 0))
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.Sent(ctx, r.ID))
	before, err := l.Latest(ctx)
	require.NoError(t, err)
	require.NoError(t, l.Settle(ctx, r.ID, Usage{Input: 20000, Output: 2000}))
	o.Remaining -= Dollar
	o.Observed++
	require.NoError(t, l.Calibrate(ctx, o, start, before.Settled))
	after, err := l.Latest(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 10600000, after.Available)
	o.Observed++
	require.NoError(t, l.Calibrate(ctx, o, start, after.Settled))
	require.EqualValues(t, after.Available, check(t, l, g).Available)
}

func TestCalibrationFailureAndOperatorStopIndependent(t *testing.T) {
	l, g, r := fixture(t)
	start := time.Unix(100, 0)
	o := Observation{Org: l.Org, Batch: g.ID, Observed: start.UnixMilli(), Expires: 110000, Remaining: 29 * Dollar}
	require.NoError(t, l.Calibrate(ctx, o, start, 0))
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.PauseAPI(ctx, false))
	bad := o
	bad.Org = "wrong"
	require.Error(t, l.Calibrate(ctx, bad, start, 0))
	require.ErrorIs(t, l.Sent(ctx, r.ID), ErrConflict)
	require.NoError(t, l.PauseAPI(ctx, true))
	o.Observed++
	require.NoError(t, l.Calibrate(ctx, o, start, 0))
	st, err := l.Stops(ctx)
	require.NoError(t, err)
	require.True(t, st.Operator)
	require.False(t, st.Calibration)
	require.ErrorIs(t, l.Sent(ctx, r.ID), ErrConflict)
	require.NoError(t, l.ReleaseUnsent(ctx, r.ID))
	l.Now = func() time.Time { return time.Unix(111, 0) }
	o.Batch = "renewed"
	o.Expires = 400000
	o.Observed = l.Now().UnixMilli()
	require.NoError(t, l.Calibrate(ctx, o, l.Now(), 0))
	st, err = l.Stops(ctx)
	require.NoError(t, err)
	require.True(t, st.Operator)
}

func TestCalibrationShrinksAfterReservation(t *testing.T) {
	for _, short := range []int64{0, 1} {
		l, g, r := fixture(t)
		now := time.Unix(100, 0)
		o := Observation{Org: l.Org, Batch: g.ID, Observed: now.UnixMilli(), Expires: 110000, Remaining: 29 * Dollar}
		require.NoError(t, l.Calibrate(ctx, o, now, 0))
		require.NoError(t, l.Reserve(ctx, r))
		cost, err := r.ReserveCost()
		require.NoError(t, err)
		o.Observed++
		o.Remaining = 290000 + cost - short
		require.NoError(t, l.Calibrate(ctx, o, now, 0))
		if short == 0 {
			require.NoError(t, l.Sent(ctx, r.ID))
			continue
		}
		require.ErrorIs(t, l.Sent(ctx, r.ID), ErrDenied)
		require.NoError(t, l.ReleaseUnsent(ctx, r.ID))
	}
}

func TestManualPeriodBudget(t *testing.T) {
	l, g, r := fixture(t)
	l.TrialKey = "local"
	now := time.Unix(20000, 0)
	l.Now = func() time.Time { return now }
	o := Observation{Org: l.Org, Batch: g.ID, Manual: true, Remaining: 100 * Dollar, Observed: now.UnixMilli(), Expires: now.Add(72 * time.Hour).UnixMilli()}
	save := func(percent int64) error {
		o.PreviousObserved = o.Observed
		o.Observed++
		o.BudgetPercent = &percent
		return l.Calibrate(ctx, o, now, 0)
	}
	snapshot := func() *Snapshot { b, err := l.Latest(ctx); require.NoError(t, err); return b }
	require.NoError(t, l.Calibrate(ctx, o, now, 0))
	require.EqualValues(t, 99, snapshot().BudgetPercent)
	require.EqualValues(t, 99*Dollar, snapshot().Available)
	// A tab opened before the upgrade cannot approve a different cap.
	for _, old := range []int64{0, 3 * Dollar, 27 * Dollar} {
		require.ErrorIs(t, l.Approve(ctx, o.Observed, old, "balanced"), ErrDenied)
	}
	require.NoError(t, l.Approve(ctx, o.Observed, snapshot().Ceiling, "balanced"))
	r.Pilot = true
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.Sent(ctx, r.ID))
	require.NoError(t, l.Unknown(ctx, r.ID))
	r.ID = "other"
	require.NoError(t, l.Reserve(ctx, r))
	require.EqualValues(t, 99*Dollar-891520, snapshot().Available)
	require.NoError(t, save(0))
	require.False(t, snapshot().Frozen)
	require.ErrorIs(t, l.Approve(ctx, o.Observed, snapshot().Ceiling, "balanced"), ErrDenied)
	require.Zero(t, snapshot().Available)
	require.ErrorIs(t, l.Sent(ctx, r.ID), ErrDenied)
	require.NoError(t, l.ReleaseUnsent(ctx, r.ID))
	require.False(t, snapshot().Warning)
	for _, limit := range []int64{0, 99 * Dollar} {
		before := o
		o.ConfirmedCeiling = limit
		require.ErrorIs(t, save(100), ErrBudgetChanged)
		require.Zero(t, snapshot().Available)
		o = before
	}
	o.ConfirmedCeiling = 100 * Dollar
	require.NoError(t, save(100))
	require.False(t, snapshot().Frozen)
	require.EqualValues(t, 100*Dollar-445760, snapshot().Available)
	require.NoError(t, l.Settle(ctx, "attempt", Usage{Input: 20000, Output: 2000}))
	require.EqualValues(t, 100*Dollar-280000, snapshot().Available)
	o.Remaining = 80 * Dollar
	require.NoError(t, save(90))
	require.NoError(t, l.Calibrate(ctx, o, now, 0))
	s := snapshot()
	require.EqualValues(t, 100*Dollar, s.Initial)
	require.EqualValues(t, 90*Dollar, s.Ceiling)
	require.EqualValues(t, 70*Dollar-280000, s.Available)
	old := o
	old.Observed++
	require.ErrorIs(t, l.Calibrate(ctx, old, now, 0), ErrConflict)
	require.ErrorIs(t, save(101), ErrDenied)
	require.ErrorIs(t, save(-1), ErrDenied)
	require.EqualValues(t, 90, snapshot().BudgetPercent)
	now = now.Add(73 * time.Hour)
	o.Batch = "new"
	o.Observed = now.UnixMilli()
	o.Expires = now.Add(72 * time.Hour).UnixMilli()
	o.Remaining = 50 * Dollar
	// Stale renewal must not replace a later preference.
	stalePercent := int64(99)
	o.BudgetPercent = &stalePercent
	o.PreviousObserved = s.Observed - 1
	require.ErrorIs(t, l.Calibrate(ctx, o, now, 0), ErrBudgetChanged)
	require.True(t, snapshot().Expired)
	o.BudgetPercent = nil
	require.NoError(t, l.Calibrate(ctx, o, now, 0))
	require.EqualValues(t, 45*Dollar, snapshot().Available)
	require.EqualValues(t, 90, snapshot().BudgetPercent)
	require.EqualValues(t, 0, snapshot().Held)
	require.Zero(t, snapshot().Settled)
	require.Zero(t, snapshot().PilotUsed)
}

func TestBudgetIncreaseWhileApprovedKeyIsOffline(t *testing.T) {
	l, g, _ := fixture(t)
	l.TrialKey = "old"
	now := time.Unix(20000, 0)
	l.Now = func() time.Time { return now }
	o := Observation{Org: l.Org, Batch: g.ID, Manual: true, Remaining: 100 * Dollar, Observed: now.UnixMilli(), Expires: now.Add(72 * time.Hour).UnixMilli()}
	require.NoError(t, l.Calibrate(ctx, o, now, 0))
	require.NoError(t, l.Approve(ctx, o.Observed, 99*Dollar, "balanced"))
	offline := l
	offline.TrialKey = ""
	percent := int64(100)
	o.PreviousObserved, o.Observed, o.BudgetPercent = o.Observed, o.Observed+1, &percent
	require.NoError(t, offline.Calibrate(ctx, o, now, 0))
	_, err := l.Balance(ctx, g.ID)
	require.ErrorIs(t, err, ErrDenied)
	require.NoError(t, l.Approve(ctx, o.Observed, 100*Dollar, "balanced"))
}
