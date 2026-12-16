package airouting

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"magicpodcast/internal/codexruntime"
	api "magicpodcast/internal/openairesponses"
)

// Pilot measures exactly one selected channel. A fallback cannot establish
// entitlement on the requested channel. Approval and account safety must be
// checked on every invocation by the backend before constructing this router.
func (r *Router) Pilot(ctx context.Context, run, grant, channel, dir string, sel codexruntime.Selection, structured bool) (Outcome, error) {
	if run == "" || grant == "" || (channel != "api" && channel != "subscription") || channel == "subscription" && dir == "" {
		return Outcome{}, api.ErrInvalid
	}
	req := api.Input{ExecutionRequest: codexruntime.ExecutionRequest{Kind: codexruntime.ExecutionKindAssistant, WorkingDirectory: dir, Selection: &sel, Prompt: "Reply with only the word OK.", ToolRestriction: &codexruntime.ToolRestriction{}}, Authorized: func() bool { return true }}
	if structured {
		req.Prompt = "Set text to OK."
		req.OutputSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string"}},"required":["text"]}`)
	}
	req.Validate = func(data json.RawMessage) error {
		var result map[string]string
		if json.Unmarshal(data, &result) != nil || len(result) != 1 || strings.TrimSpace(result["text"]) != "OK" {
			return api.ErrIncomplete
		}
		return nil
	}
	id := fmt.Sprintf("pilot/%s/%s/%s/%t/%t", run, channel, sel.ID, sel.Fast, structured)
	return r.Run(ctx, Step{ID: id, Grant: grant, Input: req, InputLimit: 1000, OutputLimit: 1000, Pilot: true, pilotChannel: channel})
}
