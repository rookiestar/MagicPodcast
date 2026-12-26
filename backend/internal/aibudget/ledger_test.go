package aibudget

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"magicpodcast/internal/database"
)

var ctx = context.Background()

func fixture(t *testing.T) (Ledger, Grant, Request) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "budget.db")
	db, err := gorm.Open(sqlite.Open(path+"?_busy_timeout=10000&_foreign_keys=on&_journal_mode=WAL"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, _ := db.DB()
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, database.ApplyMigrations(db))
	l := Ledger{DB: db, Org: "org", Project: "project", Now: func() time.Time { return time.Unix(100, 0) }}
	return l, Grant{ID: "grant", Org: l.Org, Project: l.Project, Verified: true, Observed: 99, Expires: 110, Remaining: 29 * Dollar, Ceiling: 27 * Dollar},
		Request{ID: "attempt", Step: "answer", Grant: "grant", Model: "gpt-6.2-astra", InputLimit: 20000, OutputLimit: 6144}
}
func check(t *testing.T, l Ledger, g Grant) Balance {
	t.Helper()
	b, err := l.Balance(ctx, g.ID)
	require.NoError(t, err)
	return b
}
func TestGrant(t *testing.T) {
	l, g, r := fixture(t)
	for _, f := range []func(*Grant){func(g *Grant) { g.Verified = false }, func(g *Grant) { g.Expires = 0 }, func(g *Grant) { g.Org = "other" }, func(g *Grant) { g.Expires = 100 }, func(g *Grant) { g.Remaining = g.Ceiling - 1 }} {
		bad := g
		f(&bad)
		require.ErrorIs(t, l.Activate(ctx, bad), ErrDenied)
	}
	require.NoError(t, l.Activate(ctx, g))
	require.NoError(t, l.Adjust(ctx, g.ID, "sync", "admin", "other usage", 21600000))
	require.NoError(t, l.Activate(ctx, g))
	require.True(t, check(t, l, g).Warning)
	require.EqualValues(t, 5400000, check(t, l, g).Available)
	require.NoError(t, l.Adjust(ctx, g.ID, "reverse", "admin", "correction", -21600000))
	require.False(t, check(t, l, g).Warning)
	require.Error(t, l.Adjust(ctx, g.ID, "extra", "admin", "extra", -1))
	r.Pilot = true
	r.AllocationLimit = 3 * Dollar
	for i := 0; i < 6; i++ {
		r.ID = fmt.Sprint(i)
		require.NoError(t, l.Reserve(ctx, r))
	}
	r.ID = "next"
	require.ErrorIs(t, l.Reserve(ctx, r), ErrDenied)
	require.NoError(t, l.ReleaseUnsent(ctx, "0"))
	require.NoError(t, l.Reserve(ctx, r))
}
func TestRates(t *testing.T) {
	_, _, r := fixture(t)
	cost, e := r.ReserveCost()
	require.NoError(t, e)
	require.EqualValues(t, 445760, cost)
	r.Fast = true
	cost, e = r.ReserveCost()
	require.NoError(t, e)
	require.EqualValues(t, 891520, cost)
	r.Tools = true
	_, e = r.ReserveCost()
	require.ErrorIs(t, e, ErrPrice)
	_, e = Cost("other", r.Model, Usage{})
	require.ErrorIs(t, e, ErrPrice)
	for _, u := range []Usage{{Input: 200001}, {Read: 1}, {Output: -1}, {Input: 5, Read: 4, Write: 2}} {
		_, e = Cost(Version, r.Model, u)
		require.ErrorIs(t, e, ErrPrice)
	}
	cost, e = Cost(Version, "gpt-6.1-terra", Usage{Input: 3, Read: 1, Write: 1, WriteKnown: true, Output: 1})
	require.NoError(t, e)
	require.EqualValues(t, 8, cost)
}
func TestLastDollar(t *testing.T) {
	l, g, r := fixture(t)
	g.Ceiling = 445760
	require.NoError(t, l.Activate(ctx, g))
	require.NoError(t, l.Adjust(ctx, g.ID, "one", "admin", "other", 1))
	require.ErrorIs(t, l.Reserve(ctx, r), ErrDenied)
	require.NoError(t, l.Adjust(ctx, g.ID, "undo", "admin", "correct", -1))
	start := make(chan struct{})
	results := make(chan error, 20)
	for i := 0; i < 20; i++ {
		go func(x Request, i int) { <-start; x.ID = fmt.Sprint(i); results <- l.Reserve(ctx, x) }(r, i)
	}
	close(start)
	n := 0
	for i := 0; i < 20; i++ {
		if e := <-results; e == nil {
			n++
		} else {
			require.ErrorIs(t, e, ErrDenied)
		}
	}
	require.Equal(t, 1, n)
	require.Zero(t, check(t, l, g).Available)
}
func TestRestartAndRenew(t *testing.T) {
	l, g, r := fixture(t)
	require.NoError(t, l.Activate(ctx, g))
	r.Fast = true
	r.Pilot = true
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.Sent(ctx, r.ID))
	r.ID = "unsent"
	require.NoError(t, l.Reserve(ctx, r))
	var entries []struct{ File string }
	require.NoError(t, l.DB.Raw("PRAGMA database_list").Scan(&entries).Error)
	c, err := l.DB.DB()
	require.NoError(t, err)
	require.NoError(t, c.Close())
	l.DB, err = gorm.Open(sqlite.Open(entries[0].File))
	require.NoError(t, err)
	reopened, _ := l.DB.DB()
	defer reopened.Close()
	require.NoError(t, l.Recover(ctx))
	require.EqualValues(t, 891520, check(t, l, g).Pending)
	require.Zero(t, check(t, l, g).Held)
	l.Now = func() time.Time { return time.Unix(111, 0) }
	require.ErrorIs(t, l.Reserve(ctx, r), ErrDenied)
	g.ID = "next"
	g.Observed = 111
	g.Expires = 120
	require.NoError(t, l.Activate(ctx, g))
	require.EqualValues(t, 891520, check(t, l, g).Pending)
	receipt := Usage{Input: 20000, Output: 2000}
	for i := 0; i < 2; i++ {
		require.NoError(t, l.Settle(ctx, "attempt", receipt))
	}
	b := check(t, l, g)
	require.EqualValues(t, 0, b.PilotUsed)
	require.Zero(t, b.Settled)
	require.Zero(t, b.Pending)
	require.ErrorIs(t, l.Settle(ctx, "attempt", Usage{Input: 1}), ErrConflict)
}
func TestAnomaly(t *testing.T) {
	l, g, r := fixture(t)
	require.NoError(t, l.Activate(ctx, g))
	r.Fast = true
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.Sent(ctx, r.ID))
	require.NoError(t, l.Unknown(ctx, r.ID))
	require.NoError(t, l.Settle(ctx, r.ID, Usage{Input: 20000, Output: 2000}))
	require.EqualValues(t, 611520, check(t, l, g).Available-(g.Ceiling-891520))
	r.ID = "over"
	require.NoError(t, l.Reserve(ctx, r))
	require.NoError(t, l.Sent(ctx, r.ID))
	require.ErrorIs(t, l.Settle(ctx, r.ID, Usage{Input: 20000, Output: 50000}), ErrFrozen)
	require.True(t, check(t, l, g).Frozen)
	require.Zero(t, check(t, l, g).Available)
}

func TestLoweredAllocation(t *testing.T) {
	l, g, r := fixture(t)
	require.NoError(t, l.Activate(ctx, g))
	r.AllocationLimit = 445759
	require.ErrorIs(t, l.Reserve(ctx, r), ErrDenied)
	r.AllocationLimit++
	require.NoError(t, l.Reserve(ctx, r))
	r.ID = "another"
	require.ErrorIs(t, l.Reserve(ctx, r), ErrDenied)
}

func TestPilotLastReservationAcrossGrants(t *testing.T) {
	l, g, r := fixture(t)
	require.NoError(t, l.Activate(ctx, g))
	r.Pilot = true
	r.Fast = true
	r.InputLimit, r.OutputLimit = 1000, 1000
	amount, err := r.ReserveCost()
	require.NoError(t, err)
	require.EqualValues(t, 100000, amount)
	// 29 requests of ten cents. Include one unknown charge across renewal.
	for i := 0; i < 29; i++ {
		r.ID = fmt.Sprint(i)
		require.NoError(t, l.Reserve(ctx, r))
		require.NoError(t, l.Sent(ctx, r.ID))
		if i == 0 {
			require.NoError(t, l.Unknown(ctx, r.ID))
			continue
		}
		require.NoError(t, l.Settle(ctx, r.ID, Usage{Input: 1000, Output: 1000, Fast: true}))
	}
	l.Now = func() time.Time { return time.Unix(111, 0) }
	g.ID = "renewal"
	g.Ceiling = 2 * amount
	g.Observed = 111
	g.Expires = 120
	require.NoError(t, l.Activate(ctx, g))
	r.Grant = g.ID
	results := make(chan error, 20)
	for i := 0; i < cap(results); i++ {
		x := r
		x.ID = fmt.Sprintf("new-%d", i)
		go func() { results <- l.Reserve(ctx, x) }()
	}
	accepted := 0
	for i := 0; i < cap(results); i++ {
		if e := <-results; e == nil {
			accepted++
		} else {
			require.ErrorIs(t, e, ErrDenied)
		}
	}
	require.Equal(t, 1, accepted)
	b := check(t, l, g)
	require.EqualValues(t, amount, b.PilotUsed)
	require.EqualValues(t, amount, b.Pending)
	require.EqualValues(t, amount, b.Held)
	require.Zero(t, b.Available)
}
