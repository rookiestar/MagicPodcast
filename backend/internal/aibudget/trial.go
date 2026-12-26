package aibudget

import (
	"context"
	"gorm.io/gorm"
	"slices"
	"strings"
)

const DefaultBudgetPercent int64 = 99
const MaxGrant = 100000000 * Dollar // same bound as the manual balance field
const TrialGuard = 24*60*60 + 150   // include the entire request timeout

func (l Ledger) Trial(ctx context.Context) (Grant, error) {
	var g Grant
	q := l.DB.WithContext(ctx).Raw(`SELECT g.* FROM ai_grants g JOIN ai_grant_snapshots s ON g.id=s.grant_id
 WHERE g.org=? AND g.project=? ORDER BY s.seq DESC LIMIT 1`, l.Org, l.Project).Scan(&g)
	return g, q.Error
}

var trialProfiles = []string{"quick", "quick-fast", "balanced", "balanced-fast", "deep", "deep-fast", "identity", "synthesis"}

// Unapproved modes remain paused for this grant. Require an explicit record
// even when all modes were approved, so older grants never inherit access.
func (l Ledger) ApprovedProfiles(ctx context.Context, g Grant) ([]string, error) {
	if g.TrialKey == "" || g.TrialKey != l.TrialKey {
		return nil, nil
	}
	var blocked []string
	prefix := "qualification/" + g.ID + "/"
	err := l.DB.WithContext(ctx).Raw("SELECT scope FROM ai_pauses WHERE instr(scope,?)=1", prefix).Scan(&blocked).Error
	if err != nil || !slices.Contains(blocked, prefix+"pending") {
		return nil, err
	}
	var allowed []string
	for _, key := range trialProfiles {
		if !slices.Contains(blocked, prefix+key) {
			allowed = append(allowed, key)
		}
	}
	return allowed, nil
}

// Approval is separate from calibration and bound to the exact observation
// reviewed by the operator, the project credentials and this grant only.
func (l Ledger) Approve(ctx context.Context, observed, confirmedCeiling int64, profiles ...string) error {
	if confirmedCeiling <= 0 || len(profiles) == 0 || len(profiles) > len(trialProfiles) {
		return ErrDenied
	}
	for i, key := range profiles {
		if slices.Contains(profiles[:i], key) || !slices.Contains(trialProfiles, key) || !slices.Contains(profiles, strings.TrimSuffix(key, "-fast")) {
			return ErrDenied
		}
	}
	return l.approve(ctx, observed, confirmedCeiling, profiles)
}

// ApproveProbes binds a new manual observation to the isolated pilot router.
// No business selection is qualified. Never replace an active approval.
func (l Ledger) ApproveProbes(ctx context.Context, observed int64) (Ledger, error) {
	if l.TrialKey == "" {
		return Ledger{}, ErrDenied
	}
	l.TrialKey = "probe/" + l.TrialKey
	if err := l.approve(ctx, observed, 0, nil); err != nil {
		return Ledger{}, err
	}
	return l, nil
}

func (l Ledger) approve(ctx context.Context, observed, confirmedCeiling int64, profiles []string) error {
	if l.TrialKey == "" || observed <= 0 {
		return ErrDenied
	}
	return l.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Exec(`UPDATE ai_grants SET trial_key=? WHERE trial_key<>? AND (? OR trial_key='') AND org=? AND project=? AND verified=0 AND frozen=0 AND expires>?
 AND id=(SELECT grant_id FROM ai_grant_snapshots ORDER BY seq DESC LIMIT 1)
 AND ?=(SELECT observed FROM ai_grant_snapshots ORDER BY seq DESC LIMIT 1)
 AND NOT EXISTS(SELECT 1 FROM ai_pauses WHERE scope IN ('operator','calibration'))`, l.TrialKey, l.TrialKey, len(profiles) > 0, l.Org, l.Project, l.now()+TrialGuard, observed)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return ErrDenied
		}
		var batch string
		if err := tx.Raw("SELECT grant_id FROM ai_grant_snapshots ORDER BY seq DESC LIMIT 1").Scan(&batch).Error; err != nil {
			return err
		}
		prefix := "qualification/" + batch + "/"
		if err := tx.Exec("DELETE FROM ai_pauses WHERE instr(scope,?)=1", prefix).Error; err != nil {
			return err
		}
		for _, key := range append([]string{"pending"}, trialProfiles...) {
			if !slices.Contains(profiles, key) {
				if err := tx.Exec("INSERT INTO ai_pauses(scope,reason) VALUES(?, 'unverified')", prefix+key).Error; err != nil {
					return err
				}
			}
		}
		local := l
		local.DB = tx
		s, e := local.Latest(ctx)
		if e != nil {
			return e
		}
		if s == nil || s.Available <= 0 || s.Frozen || (len(profiles) > 0 && s.Ceiling != confirmedCeiling) {
			return ErrDenied
		}
		return nil
	})
}
