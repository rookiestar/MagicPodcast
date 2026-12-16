package airouting

import (
	"time"

	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/openairesponses"
)

// Policy is a server-side snapshot for one entry. All evidence must come
// from the trusted operator or a verified account reader, never a model or
// a question payload. The zero value disables both new channels.
type Policy struct {
	Mode                                                string
	Grant                                               aibudget.Grant
	ProjectLimit, KeyLimit                              int64
	Dedicated, HardLimitsEnforced                       bool
	RechargeOff, NoPurchasedBalance, SharedSpendBounded bool
	PlanOnly                                            bool
	Verified                                            map[Capability]bool

	// No documented provider guarantee is currently available. Only simulations
	// supply this proof. Never derive it from a balance, a spending limit, an
	// operator checkbox or the absence of a payment method.
	pilotProtection *grantProtection
}

// Provider assurance bound to the verified batch and project, excluding
// paid credits, invoicing and negative balances through the request window.
type grantProtection struct {
	org, project, grant string
	through             int64
}

func (p Policy) checkGrantProtection(now time.Time) string {
	g := p.Grant
	end := now.Add(openairesponses.RequestTimeout).Unix()
	if end >= g.Expires || end-g.Observed > 43200 {
		return "grant_window_too_short"
	}
	proof := p.pilotProtection
	if proof == nil || proof.org != g.Org || proof.project != g.Project || proof.grant != g.ID || proof.through <= end {
		return "grant_only_unverified"
	}
	return ""
}

type Capability struct {
	Channel   string
	Selection codexruntime.Selection
}

func (p Policy) Check(now time.Time, l aibudget.Ledger, s Step, channel string) string {
	if s.Input.Selection == nil {
		return "profile"
	}
	sel := *s.Input.Selection
	if _, ok := sel.Resolve(); !ok {
		return "profile"
	}
	switch p.Mode {
	case "pilot":
		if !s.Pilot || s.pilotChannel != channel {
			return "pilot_only"
		}
	case "subscription", "enabled":
		if s.Pilot || !p.Verified[Capability{channel, sel}] {
			return "unverified"
		}
	default:
		return "disabled"
	}
	if channel == "subscription" {
		if !p.PlanOnly {
			return "plan_unknown"
		}
		return ""
	}
	if channel != "api" || p.Mode == "subscription" {
		return "disabled"
	}
	g := p.Grant
	controlled := !g.Verified && l.TrialKey != "" && g.TrialKey == l.TrialKey
	if !g.Verified && !controlled || g.Frozen || g.ID == "" || g.ID != s.Grant || l.Org == "" || l.Project == "" || g.Org != l.Org || g.Project != l.Project {
		return "grant_unverified"
	}
	if g.Expires <= now.Unix() || g.Observed <= 0 || g.Observed > now.Unix() || !controlled && now.Unix()-g.Observed > 43200 {
		return "snapshot_expired"
	}
	if !p.Dedicated || !p.SharedSpendBounded || !p.NoPurchasedBalance || !p.RechargeOff {
		return "additional_charge_risk"
	}
	if !p.HardLimitsEnforced || g.Ceiling <= 0 || g.Ceiling > 27*aibudget.Dollar || g.Remaining < g.Ceiling+2*aibudget.Dollar ||
		p.ProjectLimit <= 0 || p.KeyLimit <= 0 || p.ProjectLimit > g.Ceiling || p.KeyLimit > g.Ceiling {
		return "limits_unverified"
	}
	if controlled {
		if g.Expires <= now.Unix()+aibudget.TrialGuard {
			return "grant_window_too_short"
		}
		if p.ProjectLimit > aibudget.TrialLimit || p.KeyLimit > aibudget.TrialLimit {
			return "limits_unverified"
		}
		return ""
	}
	// A mode change cannot substitute for provider assurance.
	return p.checkGrantProtection(now)
}
