package aibudget

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"gorm.io/gorm"
)

var ErrBudgetChanged = fmt.Errorf("%w: budget changed", ErrConflict)

func budgetCeiling(initial, percent int64) int64 {
	return initial * percent / 100
}

type Observation struct {
	ConfirmedCeiling             int64
	BudgetPercent                *int64
	PreviousObserved             int64
	Org, Batch                   string
	Observed, Expires, Remaining int64 // page timestamps in Unix milliseconds
	Derived, Manual              bool
}
type Snapshot struct {
	BudgetPercent, Initial                                                              int64
	Observed, Expires, Remaining, Ceiling, Available, Pending, Held, Settled, PilotUsed int64
	Manual, Derived, Frozen, Expired, Stale, Warning                                    bool
}

var batchID = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

// Manual observations can estimate room but never authorize reservations.
// The original balance is fixed. Only an explicit percentage edit can raise the cap.
// Costs that settle after the read started are never assumed reflected.
func (l Ledger) Calibrate(ctx context.Context, o Observation, started time.Time, settledBefore int64) error {
	now := l.now()
	if o.BudgetPercent != nil && (!o.Manual || *o.BudgetPercent < 0 || *o.BudgetPercent > 100) {
		return ErrDenied
	}
	if o.Org != l.Org || l.Org == "" || l.Project == "" || !batchID.MatchString(o.Batch) || o.Remaining < 0 || o.Remaining > MaxGrant ||
		o.Observed < started.UnixMilli() || o.Observed/1000 > now || o.Observed/1000 < now-60 || o.Expires/1000 <= now || o.Expires > 8640000000000000 || settledBefore < 0 {
		return ErrDenied
	}
	return l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE ai_grants SET ceiling=ceiling WHERE id=?", o.Batch).Error; err != nil {
			return err
		}
		var g Grant
		q := tx.Table("ai_grants").Where("id=?", o.Batch).Find(&g)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			// Carry the preference forward, but not the prior period's settled spend.
			var previous struct{ BudgetPercent, Observed int64 }
			prior := tx.Raw(`SELECT g.budget_percent, s.observed FROM ai_grants g
 JOIN ai_grant_snapshots s ON s.grant_id=g.id
 WHERE g.org=? AND g.project=? AND g.verified=? ORDER BY s.seq DESC LIMIT 1`,
				l.Org, l.Project, !o.Manual).Scan(&previous)
			if prior.Error != nil {
				return prior.Error
			}
			percent := DefaultBudgetPercent
			if o.BudgetPercent != nil {
				if o.PreviousObserved != previous.Observed {
					return ErrBudgetChanged
				}
				percent = *o.BudgetPercent
			} else if prior.RowsAffected != 0 {
				percent = previous.BudgetPercent
			}
			local := l
			local.DB = tx
			g = Grant{
				ID: o.Batch, Org: l.Org, Project: l.Project, Observed: o.Observed / 1000, Expires: o.Expires / 1000,
				Verified: !o.Manual, Remaining: o.Remaining, BudgetPercent: percent, Ceiling: budgetCeiling(o.Remaining, percent),
			}
			if err := local.activate(ctx, g, o.Manual); err != nil {
				return err
			}
			settledBefore = 0
		}
		if g.Org != l.Org || g.Project != l.Project || g.Verified == o.Manual || g.Frozen || g.Expires != o.Expires/1000 || g.Observed > o.Observed/1000 || g.Remaining < o.Remaining {
			return ErrConflict
		}
		var last struct {
			Observed, Remaining int64
			Derived             bool
		}
		q = tx.Table("ai_grant_snapshots").Where("grant_id=?", g.ID).Order("seq desc").Limit(1).Find(&last)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected > 0 {
			if last.Observed == o.Observed && (o.BudgetPercent == nil || *o.BudgetPercent == g.BudgetPercent) && last.Remaining == o.Remaining && last.Derived == o.Derived {
				return nil
			}
			// Reject stale edits from another tab before changing either setting.
			if o.BudgetPercent != nil && o.PreviousObserved != last.Observed {
				return ErrBudgetChanged
			}
			if last.Observed >= o.Observed || last.Remaining < o.Remaining {
				return ErrConflict
			}
		}
		// Serialize the ratio and its balance observation with concurrent reservations.
		if o.BudgetPercent != nil && *o.BudgetPercent != g.BudgetPercent {
			percent := *o.BudgetPercent
			ceiling := budgetCeiling(g.Remaining, percent)
			// Check any increase under the same lock as approval and reservation.
			if ceiling > g.Ceiling && g.TrialKey != "" {
				if g.TrialKey != l.TrialKey {
					// Restoring an old key must not restore consent for a higher limit.
					g.TrialKey = ""
				} else if o.ConfirmedCeiling != ceiling {
					return ErrBudgetChanged
				}
			}
			if err := tx.Exec("UPDATE ai_grants SET budget_percent=?,ceiling=?,trial_key=? WHERE id=?", percent, ceiling, g.TrialKey, g.ID).Error; err != nil {
				return err
			}
		}
		b, err := l.preview(tx, g.ID, o.Manual)
		if err != nil {
			return err
		}
		if settledBefore > b.Settled {
			return ErrConflict
		}
		// Never release earlier holds just because another refresh reported
		// an unchanged balance. Attribute at most the observed cumulative drop.
		reflected := min(settledBefore, g.Remaining-o.Remaining)
		if err := tx.Exec("INSERT INTO ai_grant_snapshots(grant_id,observed,remaining,derived,settled_at_read) VALUES(?,?,?,?,?)", g.ID, o.Observed, o.Remaining, o.Derived, reflected).Error; err != nil {
			return err
		}
		return tx.Exec("DELETE FROM ai_pauses WHERE scope='calibration'").Error
	})
}

func (l Ledger) Latest(ctx context.Context) (*Snapshot, error) {
	var result *Snapshot
	err := l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row struct {
			GrantID                               string
			Initial, BudgetPercent                int64
			Observed, Expires, Remaining, Ceiling int64
			Manual, Derived                       bool
		}
		q := tx.Raw(`SELECT NOT g.verified AS manual,g.id grant_id,s.observed,g.expires,s.remaining,g.remaining AS initial,g.budget_percent,g.ceiling,s.derived
 FROM ai_grant_snapshots s JOIN ai_grants g ON s.grant_id=g.id
 WHERE g.org=? AND g.project=? ORDER BY s.seq DESC LIMIT 1`, l.Org, l.Project).Scan(&row)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		now := l.now()
		result = &Snapshot{
			Initial: row.Initial, BudgetPercent: row.BudgetPercent, Ceiling: row.Ceiling, Remaining: row.Remaining,
			Manual: row.Manual, Derived: row.Derived, Observed: row.Observed, Expires: row.Expires * 1000,
			Expired: row.Expires <= now, Stale: !row.Manual && now-row.Observed/1000 > 43200,
		}
		if result.Expired {
			return nil
		}
		b, e := l.preview(tx, row.GrantID, row.Manual)
		if e != nil {
			return e
		}
		result.Warning = b.Warning
		result.Available, result.Pending, result.Held, result.Settled, result.PilotUsed, result.Frozen = b.Available, b.Pending, b.Held, b.Settled, b.PilotUsed, b.Frozen
		return nil
	})
	return result, err
}

// The operator stop survives calibration, grant renewal and process restarts.
// Mark the reader unverified before leaving the process, even on cancellation.
func (l Ledger) PauseAPI(ctx context.Context, operator bool) error {
	scope, reason := "calibration", "grant_unverified"
	if operator {
		scope, reason = "operator", "operator_stop"
	}
	return l.DB.WithContext(ctx).Exec("INSERT INTO ai_pauses(scope,reason) VALUES(?,?) ON CONFLICT(scope) DO NOTHING", scope, reason).Error
}

type Stops struct{ Operator, Calibration bool }

func (l Ledger) Stops(ctx context.Context) (Stops, error) {
	var st Stops
	err := l.DB.WithContext(ctx).Raw("SELECT EXISTS(SELECT 1 FROM ai_pauses WHERE scope='operator') operator, EXISTS(SELECT 1 FROM ai_pauses WHERE scope='calibration') calibration").Scan(&st).Error
	return st, err
}

// One dedicated project per ledger. Controls can only reduce permissions.
var entryNames = [...]string{"identity", "synthesis", "episode", "persona"}

func (l Ledger) OnlySubscription(ctx context.Context, entry string) error {
	for _, name := range entryNames {
		if entry == name {
			return l.DB.WithContext(ctx).Exec("INSERT INTO ai_pauses(scope,reason) VALUES(?, 'subscription_only') ON CONFLICT DO NOTHING", "entry/"+entry).Error
		}
	}
	return ErrDenied
}

type EntrySummary struct {
	Entry                                      string
	Restricted                                 bool
	API, Subscription, Switched, Cost, Pending int64
}

// Lifetime totals are distinct from the active grant snapshot. Never send
// prompts, step identifiers, credentials or raw provider replies to the client.
func (l Ledger) Entries(ctx context.Context) ([]EntrySummary, error) {
	var entries []EntrySummary
	err := l.DB.WithContext(ctx).Raw(`WITH names(entry) AS (VALUES (?),(?),(?),(?))
 SELECT n.entry, EXISTS(SELECT 1 FROM ai_pauses WHERE scope='entry/'||n.entry) restricted,
 SUM(CASE WHEN a.state IN ('sent','unknown','settled') OR r.api!='skipped' THEN 1 ELSE 0 END) api,
 SUM(CASE WHEN r.subscription!='skipped' THEN 1 ELSE 0 END) subscription,
 SUM(CASE WHEN r.subscription!='skipped' AND r.reason NOT IN ('','disabled','subscription_only','operator_stop') THEN 1 ELSE 0 END) switched,
 SUM(CASE WHEN a.state='settled' THEN a.cost ELSE 0 END) cost,
 SUM(CASE WHEN a.state='unknown' THEN a.reserved ELSE 0 END) pending
 FROM names n LEFT JOIN ai_routes r ON r.entry=n.entry AND r.org=? AND r.project=?
 LEFT JOIN ai_attempts a ON a.id=r.step GROUP BY n.entry ORDER BY n.entry`, entryNames[0], entryNames[1], entryNames[2], entryNames[3], l.Org, l.Project).Scan(&entries).Error
	return entries, err
}

// SpeedSummary reports only aggregated attempts. A subscription execution
// has no speed receipt, even when Fast was requested.
type SpeedSummary struct {
	Entry, Profile, Channel, Actual string
	Fast                            bool
	Attempts                        int64
}

func (l Ledger) Speeds(ctx context.Context) ([]SpeedSummary, error) {
	var rows []SpeedSummary
	err := l.DB.WithContext(ctx).Raw(`WITH scoped AS (
 SELECT entry,profile,fast,api,subscription,actual_tier FROM ai_routes WHERE org=? AND project=?
 ), attempts AS (
 SELECT entry,profile,fast,'API' channel,CASE actual_tier WHEN 'default' THEN 'Standard' WHEN 'fast' THEN 'Fast' WHEN 'priority' THEN 'Fast' ELSE 'unknown' END actual FROM scoped WHERE api!='skipped'
 UNION ALL SELECT entry,profile,fast,'subscription','unknown' FROM scoped WHERE subscription!='skipped'
 ) SELECT entry,profile,fast,channel,actual,COUNT(*) attempts FROM attempts GROUP BY entry,profile,fast,channel,actual ORDER BY entry,profile,fast,channel,actual`, l.Org, l.Project).Scan(&rows).Error
	return rows, err
}
