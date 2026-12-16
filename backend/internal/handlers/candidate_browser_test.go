package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/episodecopilot"
	"magicpodcast/internal/openairesponses"
	"sync/atomic"
	"testing"
)

type offlineEpisode struct{ codexruntime.Runtime }

func (offlineEpisode) Describe(context.Context, uint) (episodecopilot.ContextScope, error) {
	return episodecopilot.ContextScope{EpisodeID: 201, TranscriptAvailable: true}, nil
}
func (offlineEpisode) Load(context.Context, uint, bool) (episodecopilot.EpisodeContext, error) {
	return episodecopilot.EpisodeContext{EpisodeID: 201, EpisodeTitle: "候选版问答", Transcript: "测试节目原文。"}, nil
}

// Only installed in TestGrantBrowserHarness. No model client or credentials.
func registerCandidateFixture(t *testing.T, r *gin.Engine, db *gorm.DB) {
	service, e := episodecopilot.NewService(offlineEpisode{}, offlineEpisode{}, t.TempDir())
	require.NoError(t, e)
	h := NewEpisodeCopilotHandler(service)
	dispatch := &airouting.Router{Ledger: aibudget.Ledger{DB: db, Org: "org-test", Project: "proj_test"},
		Policy: func(step airouting.Step) airouting.Policy {
			return airouting.Policy{Mode: "subscription", PlanOnly: true, Verified: map[airouting.Capability]bool{{Channel: "subscription", Selection: *step.Input.Selection}: true}}
		},
		Subscription: func(ctx context.Context, req codexruntime.ExecutionRequest, delta func(string) error) (o openairesponses.Result, err error) {
			if len(req.ToolRestriction.Allowed) > 0 {
				o.Data = []byte(`{"resources":[],"conflicts":[],"limitations":[]}`)
				return o, nil
			}
			profile, _ := req.Selection.Resolve()
			text := fmt.Sprintf("本轮使用 %s %s %s [逐字稿 L1-L1]。", profile.Model, profile.Effort, profile.ServiceTierName)
			o.Data, _ = json.Marshal(map[string]string{"text": text})
			return o, delta(text)
		}}
	var count atomic.Uint64
	g := r.Group("/api/v1/episodes/:id/copilot", func(c *gin.Context) {
		c.Request = c.Request.WithContext(dispatch.Bind(c.Request.Context(), fmt.Sprintf("offline-%d", count.Add(1)), "", func() bool { return true }, nil))
	})
	g.GET("/context", h.Context)
	g.POST("/questions", h.Ask)
}
