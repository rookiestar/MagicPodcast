package codexruntime

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSubscriptionSelection(t *testing.T) {
	for _, id := range []ModelProfileID{"quick", "balanced", "deep", "identity", "synthesis", "unknown"} {
		for _, fast := range []bool{false, true} {
			p, e := resolveProtocolProfile(id, &Selection{ID: id, Fast: fast})
			if id == "unknown" || fast && (id == "identity" || id == "synthesis") {
				require.Error(t, e)
				continue
			}
			require.NoError(t, e)
			if fast {
				require.Equal(t, "priority", p.ServiceTier)
			} else {
				require.Empty(t, p.ServiceTier)
			}
			require.Equal(t, id, p.ProfileID)
		}
	}
	_, e := resolveProtocolProfile("deep", &Selection{ID: "quick"})
	require.Error(t, e)
}

func TestSubscriptionSelectionSDK(t *testing.T) {
	host, root := newFakeSDKHostForProfiles(t, map[string]string{"FAKE_CODEX_MODEL_CATALOG": `[
 {"model":"gpt-6.1-terra","efforts":["medium","high"],"tiers":["priority"]},
 {"model":"gpt-6.2-astra","efforts":["low"],"tiers":["priority"]},
 {"model":"gpt-6.3-astra","efforts":["medium"],"tiers":["priority"]}]`})
	ctx := context.Background()
	for _, id := range []ModelProfileID{"quick", "balanced", "deep", "identity", "synthesis"} {
		for _, fast := range []bool{false, true} {
			sel := Selection{ID: id, Fast: fast}
			p, ok := sel.Resolve()
			if !ok {
				continue
			}
			dir := newExecutionDir(t, root, "candidate-")
			snap, err := host.CreateExecution(ctx, ExecutionRequest{Kind: ExecutionKindAssistant, WorkingDirectory: dir, Prompt: "Answer using the supplied episode context.", Selection: &sel, ToolRestriction: &ToolRestriction{}})
			require.NoError(t, err)
			events, err := host.SubscribeExecution(ctx, snap.ID)
			require.NoError(t, err)
			_ = collectEvents(events)
			final, err := host.GetExecution(ctx, snap.ID)
			require.NoError(t, err)
			require.Equal(t, StatusCompleted, final.Status)
			observed := observedTurnParameters(t, dir)
			require.Equal(t, p.Model, observed.Model)
			require.Equal(t, p.Effort, observed.Effort)
			require.Equal(t, p.ServiceTier, observed.ServiceTier)
		}
	}
}

func TestSubscriptionDeepTransientCatalog(t *testing.T) {
	host, root := newFakeSDKHostForProfiles(t, map[string]string{"FAKE_CODEX_PARTIAL_FIRST": "1", "FAKE_CODEX_MODEL_CATALOG": `[{"model":"gpt-6.3-astra","efforts":["medium"],"tiers":["priority"]}]`})
	for _, fast := range []bool{false, true} {
		dir := newExecutionDir(t, root, "deep-recheck-")
		ctx := context.Background()
		snap, err := host.CreateExecution(ctx, ExecutionRequest{Kind: ExecutionKindAssistant, WorkingDirectory: dir, Prompt: "Check public evidence.", Selection: &Selection{ID: "deep", Fast: fast}, ToolRestriction: &ToolRestriction{Allowed: []ToolCapability{ToolWebSearch}}})
		require.NoError(t, err)
		events, err := host.SubscribeExecution(ctx, snap.ID)
		require.NoError(t, err)
		_ = collectEvents(events)
		final, err := host.GetExecution(ctx, snap.ID)
		require.NoError(t, err)
		require.Equal(t, StatusCompleted, final.Status)
		got := observedTurnParameters(t, dir)
		require.Equal(t, "gpt-6.3-astra", got.Model)
		require.Equal(t, "medium", got.Effort)
		require.Equal(t, map[bool]string{true: "priority", false: ""}[fast], got.ServiceTier)
	}
}
