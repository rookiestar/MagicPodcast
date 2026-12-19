package episodecopilot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
)

// Kept off the reader-facing coverage object. The private replay exports
// positions, never prompts, model responses or the generated queries.
type comparisonDiagnostics struct {
	Reason    string `json:"reason,omitempty"`
	ModelMS   int64  `json:"model_ms"`
	RankingMS int64  `json:"ranking_ms"`
	Targets   []uint `json:"targets,omitempty"`
	Supported []int  `json:"supported,omitempty"`
	rankings  [][]contentsearch.Hit
}

func comparisonFailure(parent, work context.Context, err error) string {
	code := codexruntime.StructuredFailureCode(err)
	switch {
	case errors.Is(parent.Err(), context.DeadlineExceeded):
		return "caller_timeout"
	case parent.Err() != nil:
		return "caller_cancelled"
	case errors.Is(work.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return "model_timeout"
	case code == codexruntime.ErrorStructuredParse:
		return "parse_failed"
	case code == codexruntime.ErrorStructuredShape:
		return "invalid_plan"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "execution_failed"
	}
}

func readComparisonPlan(raw json.RawMessage, proofMode bool, initial []contentsearch.Hit) (comparisonPlan, string, string) {
	var p comparisonPlan
	var answer string
	if !json.Valid(raw) {
		return p, "", "parse_failed"
	}
	if proofMode {
		var proof pairedProof
		if json.Unmarshal(raw, &proof) != nil {
			return p, "", "invalid_plan"
		}
		var ok bool
		p, answer, ok = proof.checkedPlan(initial)
		if !ok {
			return p, "", "invalid_plan"
		}
	} else {
		if json.Unmarshal(raw, &p) != nil || p.Supported == nil || p.Missing == nil || len(p.Missing) > 2 {
			return p, "", "invalid_plan"
		}
		for _, n := range p.Supported {
			if n < 1 || n > len(initial) {
				return p, "", "invalid_plan"
			}
		}
	}
	for _, side := range p.Missing {
		if strings.TrimSpace(side.Query) == "" || utf8.RuneCountInString(side.Query) > 240 {
			return p, "", "invalid_plan"
		}
	}
	return p, answer, ""
}
