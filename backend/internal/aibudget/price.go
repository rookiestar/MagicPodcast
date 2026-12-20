// Package aibudget meters direct API requests only. Codex plan use has no USD entry.
package aibudget

import "errors"

const Version = "2026-12-15-standard-30m"
const Dollar int64 = 1000000

var ErrPrice = errors.New("unsupported or incomplete API price")

// Output includes reasoning. Missing cache-write detail is charged conservatively.
type Usage struct {
	Input, Read, Write, Output int64
	WriteKnown, Fast           bool
	Total                      *int64 `json:"total_tokens,omitempty"` // Reporting only. Pricing still requires input and output.
}
type Request struct {
	// When configured, enforce a stricter operator limit inside the reservation transaction.
	AllocationLimit         int64
	ID, Step, Grant, Model  string
	InputLimit, OutputLimit int64
	Fast, Pilot, Tools      bool
}

func (r Request) ReserveCost() (int64, error) {
	if r.Tools || r.InputLimit <= 0 || r.OutputLimit <= 0 {
		return 0, ErrPrice
	}
	return Cost(Version, r.Model, Usage{Input: r.InputLimit, Output: r.OutputLimit, Fast: r.Fast})
}

// Rates in hundredths of a microdollar per token. Round once per request.
func Cost(version, model string, u Usage) (int64, error) {
	if version != Version || u.Input < 0 || u.Input > 200000 || u.Output < 0 || u.Output > 128000 ||
		u.Read < 0 || u.Read > u.Input || u.Write < 0 || u.Write > u.Input-u.Read {
		return 0, ErrPrice
	}
	var multiplier int64
	switch model {
	case "gpt-6.1-terra":
		multiplier = 1
	case "gpt-6.2-astra", "gpt-6.3-astra":
		multiplier = 8
	default:
		return 0, ErrPrice
	}
	if u.Fast {
		multiplier *= 2
	}
	if !u.WriteKnown {
		u.Write = u.Input - u.Read
	}
	amount := 100*(u.Input-u.Read-u.Write) + 5*u.Read + 125*u.Write + 500*u.Output
	return (amount*multiplier + 99) / 100, nil
}
