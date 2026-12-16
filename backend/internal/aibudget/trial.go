package aibudget

import (
	"context"
	"gorm.io/gorm"
)

const TrialLimit = 3 * Dollar
const TrialGuard = 24*60*60 + 150 // include the entire request timeout

func (l Ledger) Trial(ctx context.Context) (Grant, error) {
	var g Grant
	q := l.DB.WithContext(ctx).Raw(`SELECT g.* FROM ai_grants g JOIN ai_grant_snapshots s ON g.id=s.grant_id
 WHERE g.org=? AND g.project=? ORDER BY s.seq DESC LIMIT 1`, l.Org, l.Project).Scan(&g)
	return g, q.Error
}

// Approval is separate from calibration and bound to the exact observation
// reviewed by the operator, the project credentials and this grant only.
func (l Ledger) Approve(ctx context.Context, observed int64) error {
	if l.TrialKey == "" || observed <= 0 {
		return ErrDenied
	}
	return l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Exec(`UPDATE ai_grants SET trial_key=? WHERE org=? AND project=? AND verified=0 AND frozen=0 AND expires>?
 AND id=(SELECT grant_id FROM ai_grant_snapshots ORDER BY seq DESC LIMIT 1)
 AND ?=(SELECT observed FROM ai_grant_snapshots ORDER BY seq DESC LIMIT 1)
 AND NOT EXISTS(SELECT 1 FROM ai_pauses WHERE scope IN ('operator','calibration'))`, l.TrialKey, l.Org, l.Project, l.now()+TrialGuard, observed)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return ErrDenied
		}
		local := l
		local.DB = tx
		s, e := local.Latest(ctx)
		if e != nil {
			return e
		}
		if s == nil || s.Available <= 0 || s.PilotUsed >= TrialLimit || s.Pending > 0 || s.Held > 0 || s.Frozen {
			return ErrDenied
		}
		return nil
	})
}
