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
	require.EqualValues(t, 27*Dollar, snapshot().Available)
	r.Pilot = true
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.Sent(ctx, r.ID))
	require.NoError(t, l.Settle(ctx, r.ID, Usage{Input: 20000, Output: 2000}))
	s := snapshot()
	require.EqualValues(t, 280000, s.Settled)
	o.Observed++
	o.Remaining -= s.Settled
	require.NoError(t, apply(o, s.Settled))
	require.EqualValues(t, 26720000, snapshot().Available)
	o.Observed++
	o.Remaining = 12 * Dollar
	require.NoError(t, apply(o, s.Settled))
	require.EqualValues(t, 10*Dollar, snapshot().Available)
	for _, mutate := range []func(*Observation){func(x *Observation) { x.Remaining++ }, func(x *Observation) { x.Org = "wrong" }, func(x *Observation) { x.Expires += 1000 }, func(x *Observation) { x.Observed -= 10 }, func(x *Observation) { x.Batch = "another" }, func(x *Observation) { x.Expires = 0 }} {
		bad := o
		bad.Observed++
		mutate(&bad)
		require.Error(t, apply(bad, s.Settled))
		require.EqualValues(t, 10*Dollar, snapshot().Available)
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
	require.EqualValues(t, 27*Dollar-445760, snapshot().Available)
	require.EqualValues(t, 280000+445760, snapshot().PilotUsed)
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
	require.EqualValues(t, 8720000, after.Available)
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
		o.Remaining = 2*Dollar + cost - short
		require.NoError(t, l.Calibrate(ctx, o, now, 0))
		if short == 0 {
			require.NoError(t, l.Sent(ctx, r.ID))
			continue
		}
		require.ErrorIs(t, l.Sent(ctx, r.ID), ErrDenied)
		require.NoError(t, l.ReleaseUnsent(ctx, r.ID))
	}
}
