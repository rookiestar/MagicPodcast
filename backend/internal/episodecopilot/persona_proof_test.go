package episodecopilot

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/contentsearch"
	"testing"
)

func TestComparisonPreparedAnswerRequiresTwoExactSources(t *testing.T) {
	hits := []contentsearch.Hit{{EpisodeID: 81, Text: "我问各自如何培训。"}, {EpisodeID: 82, Text: "之后要根据个人需要辅导。"}}
	payload := []byte(`{"sides":[{"episode":81,"query":"如何培训","source":1,"quote":"各自如何培训"},{"episode":82,"query":"后续辅导","source":2,"quote":"根据个人需要辅导"}],"complete":true,"answer":"我问各自如何培训 [库内 S1]。后来要根据个人需要辅导 [库内 S2]。"}`)
	for _, test := range []struct {
		name       string
		change     func(*pairedProof)
		sufficient bool
		missing    int
	}{
		{"verified", func(*pairedProof) {}, true, 0},
		{"other episode", func(p *pairedProof) { p.Sides[1].Episode = 81 }, false, 1},
		{"text not said", func(p *pairedProof) { p.Sides[0].Quote = "他要求统一培训" }, false, 1},
		{"same source twice", func(p *pairedProof) { p.Sides[1] = p.Sides[0] }, false, 0},
		{"source not cited", func(p *pairedProof) { p.Answer = "我只确认培训 [库内 S1]。" }, false, 0},
		{"unknown citation", func(p *pairedProof) { p.Answer += " [库内 S3]" }, false, 0},
		{"needs external verification", func(p *pairedProof) { p.Complete = false }, false, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			var proof pairedProof
			require.NoError(t, json.Unmarshal(payload, &proof))
			test.change(&proof)
			plan, answer, ok := proof.checkedPlan(hits)
			require.True(t, ok)
			require.Equal(t, test.sufficient, plan.coversComparison(hits))
			require.Equal(t, test.sufficient, answer != "")
			require.Len(t, plan.Missing, test.missing)
		})
	}
}
