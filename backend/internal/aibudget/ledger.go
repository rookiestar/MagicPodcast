package aibudget

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"
)

var (
	ErrDenied   = errors.New("API budget unavailable")
	ErrConflict = errors.New("attempt already recorded or incompatible receipt")
	ErrFrozen   = errors.New("API suspended for reconciliation")
)

type Ledger struct {
	TrialKey     string `json:"-"`
	DB           *gorm.DB
	Org, Project string
	Now          func() time.Time
}
type Grant struct {
	BudgetPercent                         int64
	TrialKey                              string `json:"-"`
	ID, Org, Project                      string
	Observed, Expires, Remaining, Ceiling int64
	Verified, Frozen                      bool
}
type Balance struct {
	Initial                                                           int64
	Expires                                                           int64
	Ceiling, Settled, Pending, Held, Adjustment, PilotUsed, Available int64
	Warning, Frozen, Overcommitted                                    bool
}

func (b Balance) committed() int64 {
	return b.Settled + b.Held + b.Pending + b.Adjustment
}

func (l Ledger) now() int64 {
	if l.Now != nil {
		return l.Now().Unix()
	}
	return time.Now().Unix()
}

// Activate only an independently verified grant. Retrying a snapshot cannot
// reset spend or extend its expiry. Reductions are audited adjustments.
func (l Ledger) Activate(ctx context.Context, g Grant) error {
	// This entry point accepts a verified absolute ceiling, independent of the manual form.
	if g.Remaining > 0 && g.Remaining <= MaxGrant && g.Ceiling >= 0 && g.Ceiling <= g.Remaining {
		g.BudgetPercent = g.Ceiling * 100 / g.Remaining
	}
	return l.activate(ctx, g, false)
}
func (l Ledger) activate(ctx context.Context, g Grant, manual bool) error {
	now := l.now()
	if g.ID == "" || g.Org == "" || g.Project == "" || g.Org != l.Org || g.Project != l.Project || g.Verified == manual || g.Frozen ||
		g.Observed <= 0 || g.Observed > now || g.Expires <= now || g.Remaining < 0 || g.Ceiling < 0 || g.Ceiling > g.Remaining || g.Remaining > MaxGrant || g.BudgetPercent < 0 || g.BudgetPercent > 100 {
		return ErrDenied
	}
	return l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`INSERT INTO ai_grants(id,org,project,observed,expires,remaining,ceiling,verified,budget_percent)
 SELECT ?,?,?,?,?,?,?,?,? WHERE NOT EXISTS(SELECT 1 FROM ai_grants WHERE expires>? AND id<>?)
 ON CONFLICT(id) DO NOTHING`, g.ID, g.Org, g.Project, g.Observed, g.Expires, g.Remaining, g.Ceiling, g.Verified, g.BudgetPercent, now, g.ID)
		if result.Error != nil {
			return result.Error
		}
		var saved Grant
		if err := tx.Table("ai_grants").Where("id=?", g.ID).Take(&saved).Error; err != nil {
			return ErrDenied
		}
		if saved != g {
			return ErrConflict
		}
		return nil
	})
}

func (l Ledger) Balance(ctx context.Context, id string) (Balance, error) {
	return l.balance(l.DB.WithContext(ctx), id)
}

func (l Ledger) balance(tx *gorm.DB, id string) (Balance, error) {
	if l.TrialKey != "" {
		var approved bool
		if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM ai_grants WHERE id=? AND verified=0 AND trial_key=?)", id, l.TrialKey).Scan(&approved).Error; err != nil {
			return Balance{}, err
		}
		if approved {
			return l.preview(tx, id, true)
		}
	}
	return l.preview(tx, id, false)
}
func (l Ledger) preview(tx *gorm.DB, id string, manual bool) (Balance, error) {
	var b Balance
	// Old holds can still settle after renewal. Settled costs are per grant.
	r := tx.Raw(`SELECT g.ceiling,g.expires,g.remaining AS initial,
 EXISTS(SELECT 1 FROM ai_grants WHERE frozen=1) frozen,
 COALESCE((SELECT SUM(cost) FROM ai_attempts WHERE grant_id=g.id AND state='settled'),0) settled,
 COALESCE((SELECT SUM(delta) FROM ai_adjustments WHERE grant_id=g.id),0) adjustment,
 COALESCE((SELECT SUM(reserved) FROM ai_attempts WHERE state IN ('reserved','sent')),0) held,
 COALESCE((SELECT SUM(reserved) FROM ai_attempts WHERE state='unknown'),0) pending,
 COALESCE((SELECT SUM(CASE WHEN state='settled' THEN cost ELSE reserved END)
 FROM ai_attempts WHERE grant_id=g.id AND pilot=1 AND state!='released'),0) pilot_used
 FROM ai_grants g WHERE id=? AND org=? AND project=? AND verified=? AND expires>?`, id, l.Org, l.Project, !manual, l.now()).Scan(&b)
	if r.Error != nil {
		return b, r.Error
	}
	if r.RowsAffected != 1 {
		return b, ErrDenied
	}
	spent := b.committed()
	b.Overcommitted = spent > b.Ceiling
	b.Warning = b.Ceiling > 0 && spent*5 >= b.Ceiling*4
	if !b.Frozen {
		b.Available = max(int64(0), b.Ceiling-spent)
		var snapshot struct{ Observed, LimitAmount int64 }
		// Keep the tightest observed bound for the entire grant. A second
		// read can never create spendable budget or count a receipt twice.
		q := tx.Raw(`SELECT MAX(observed) observed,MIN(remaining+settled_at_read) limit_amount FROM ai_grant_snapshots WHERE grant_id=? GROUP BY grant_id`, id).Scan(&snapshot)
		if q.Error != nil {
			return b, q.Error
		}
		if q.RowsAffected > 0 {
			room := snapshot.LimitAmount - (b.Initial - b.Ceiling) - b.Settled - b.Held - b.Pending
			b.Overcommitted = b.Overcommitted || room < 0
			b.Available = min(b.Available, max(int64(0), room))
			if manual && b.Expires <= l.now()+TrialGuard || !manual && l.now()-snapshot.Observed/1000 > 43200 || l.now() < snapshot.Observed/1000 {
				b.Overcommitted = true
				b.Available = 0
			}
		}
	}
	return b, nil
}

// Reserve commits before returning. No outbound work runs under the SQLite lock.
func (l Ledger) Reserve(ctx context.Context, r Request) error {
	amount, err := r.ReserveCost()
	if err != nil {
		return err
	}
	if r.ID == "" || r.Step == "" {
		return ErrDenied
	}
	return l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Write first: SQLite serializes contenders before they read availability.
		if err := tx.Exec("UPDATE ai_grants SET ceiling=ceiling WHERE id=?", r.Grant).Error; err != nil {
			return err
		}
		if !r.Pilot {
			if _, err := l.preview(tx, r.Grant, false); err != nil {
				return err
			}
		}
		b, err := l.balance(tx, r.Grant)
		if err != nil {
			return err
		}
		if b.Frozen {
			return ErrFrozen
		}
		// Available already accounts for pending attempts and all concurrent holds.
		if amount > b.Available || r.AllocationLimit < 0 || (r.AllocationLimit > 0 && amount+b.committed() > r.AllocationLimit) {
			return ErrDenied
		}
		ins := tx.Exec(`INSERT INTO ai_attempts(id,grant_id,step,model,fast,pilot,price_version,reserved,created,state)
 VALUES(?,?,?,?,?,?,?,?,?,'reserved') ON CONFLICT(id) DO NOTHING`, r.ID, r.Grant, r.Step, r.Model, r.Fast, r.Pilot, Version, amount, l.now())
		if ins.Error != nil {
			return ins.Error
		}
		if ins.RowsAffected != 1 {
			return ErrConflict
		}
		return nil
	})
}

func (l Ledger) transition(ctx context.Context, id, from, to string) error {
	r := l.DB.WithContext(ctx).Exec(`UPDATE ai_attempts SET state=? WHERE id=? AND state=?
 AND grant_id IN (SELECT id FROM ai_grants WHERE org=? AND project=?)
 AND (?!='sent' OR (NOT EXISTS(SELECT 1 FROM ai_grants WHERE frozen=1)
 AND NOT EXISTS(SELECT 1 FROM ai_pauses WHERE scope IN ('operator','calibration') OR scope=(SELECT 'entry/'||entry FROM ai_routes WHERE step=ai_attempts.step))

 AND grant_id IN (SELECT id FROM ai_grants WHERE expires>? AND (verified=1 OR (ai_attempts.pilot=1 AND trial_key<>'' AND trial_key=? AND expires>?)))))`,
		to, id, from, l.Org, l.Project, to, l.now(), l.TrialKey, l.now()+TrialGuard)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrConflict
	}
	return nil
}
func (l Ledger) Sent(ctx context.Context, id string) error {
	// Recheck the full commitment behind the write lock. A calibration or
	// late receipt can shrink the budget between reservation and dispatch.
	return l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		local := l
		local.DB = tx
		if err := local.transition(ctx, id, "reserved", "sent"); err != nil {
			return err
		}
		var grant string
		if err := tx.Raw("SELECT grant_id FROM ai_attempts WHERE id=?", id).Scan(&grant).Error; err != nil {
			return err
		}
		b, err := l.balance(tx, grant)
		if err != nil {
			return err
		}
		if b.Overcommitted || b.Frozen {
			return ErrDenied
		}
		return nil
	})
}
func (l Ledger) ReleaseUnsent(ctx context.Context, id string) error {
	return l.transition(ctx, id, "reserved", "released")
}
func (l Ledger) Unknown(ctx context.Context, id string) error {
	return l.transition(ctx, id, "sent", "unknown")
}

// A total alone cannot determine cost. Keep the full hold and record only usage.
func (l Ledger) UnknownWithTotal(ctx context.Context, id string, total int64) error {
	if total < 0 {
		return l.Unknown(ctx, id)
	}
	receipt, err := json.Marshal(struct {
		Total int64 `json:"total_tokens"`
	}{total})
	if err != nil {
		return err
	}
	r := l.DB.WithContext(ctx).Exec(`UPDATE ai_attempts SET state='unknown',receipt=?
 WHERE id=? AND state='sent' AND grant_id IN (SELECT id FROM ai_grants WHERE org=? AND project=?)`, string(receipt), id, l.Org, l.Project)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrConflict
	}
	return nil
}

// Only call on a definitive non-billable rejection.
func (l Ledger) Rejected(ctx context.Context, id string) error {
	return l.transition(ctx, id, "sent", "released")
}

// Recover is run before accepting new work. A crash after the dispatch marker
// leaves the full hold intact. An unsent reservation cannot have been billed.
func (l Ledger) Recover(ctx context.Context) error {
	return l.DB.WithContext(ctx).Exec(`UPDATE ai_attempts SET state=CASE state WHEN 'sent' THEN 'unknown' ELSE 'released' END
 WHERE state IN ('sent','reserved') AND grant_id IN (SELECT id FROM ai_grants WHERE org=? AND project=?)`, l.Org, l.Project).Error
}

func (l Ledger) Settle(ctx context.Context, id string, u Usage) error {
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	var anomaly error
	err = l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE ai_attempts SET cost=cost WHERE id=?", id).Error; err != nil {
			return err
		}
		var a struct {
			GrantID, Model, PriceVersion, State, Receipt string
			Reserved                                     int64
			Fast                                         bool
		}
		if err := tx.Table("ai_attempts").Where("id=? AND grant_id IN (SELECT id FROM ai_grants WHERE org=? AND project=?)", id, l.Org, l.Project).Take(&a).Error; err != nil {
			return err
		}
		if a.State == "settled" && a.Receipt == string(raw) {
			return nil
		}
		if a.State != "sent" && a.State != "unknown" {
			return ErrConflict
		}
		cost, priceErr := Cost(a.PriceVersion, a.Model, u)
		if priceErr != nil || cost > a.Reserved || u.Fast && !a.Fast {
			anomaly = ErrFrozen
			if err := tx.Exec("UPDATE ai_grants SET frozen=1 WHERE id=?", a.GrantID).Error; err != nil {
				return err
			}
		}
		if priceErr != nil {
			return tx.Exec("UPDATE ai_attempts SET state='unknown' WHERE id=?", id).Error
		}
		return tx.Exec("UPDATE ai_attempts SET state='settled',cost=?,receipt=? WHERE id=?", cost, string(raw), id).Error
	})
	if err != nil {
		return err
	}
	return anomaly
}

// Adjust records additional consumption (positive) or corrections (negative).
func (l Ledger) Adjust(ctx context.Context, grant, id, actor, reason string, delta int64) error {
	if id == "" || actor == "" || reason == "" || delta == 0 || delta > MaxGrant || delta < -MaxGrant {
		return ErrDenied
	}
	return l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE ai_grants SET ceiling=ceiling WHERE id=?", grant).Error; err != nil {
			return err
		}
		b, err := l.balance(tx, grant)
		if err != nil {
			return err
		}
		if b.Adjustment+delta < 0 {
			return ErrDenied
		}
		return tx.Exec("INSERT INTO ai_adjustments(id,grant_id,delta,actor,reason,created) VALUES(?,?,?,?,?,?)", id, grant, delta, actor, reason, l.now()).Error
	})
}
